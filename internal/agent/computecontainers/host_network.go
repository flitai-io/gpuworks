package computecontainers

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"gpuworks.ai/gpuworks/internal/agent/ccguest"
	"gpuworks.ai/gpuworks/internal/agent/ccnet"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// A compute container on the node's own network (proto.ComputeContainerHostNetwork):
// it talks to its peers on other nodes without a layer in between, over RDMA too.
// The node has at most one, and with it all its cards.

// rdmaArgs give a container the node's RDMA devices, and let it register memory
// with them.
var rdmaArgs = []string{"--device", "/dev/infiniband", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK"}

// useHostNetwork puts cc on the node's network, below the cgroup its packets are
// told by. Where there can be none it runs all the same, reported as not isolated.
func (m *Manager) useHostNetwork(ctx context.Context, cc *runtime.WorkloadSpec, network proto.ComputeContainerHostNetwork) {
	cc.Network, cc.HostNetwork = "", true
	// Raw sockets could send as anybody on the node's network, and listen in.
	cc.DockerArgs = append(cc.DockerArgs, "--cap-drop", "NET_RAW")
	if network.RDMA {
		cc.DockerArgs = append(cc.DockerArgs, rdmaArgs...)
	}
	if parent, _, err := m.hostCgroup(ctx); err == nil {
		cc.DockerArgs = append(cc.DockerArgs, "--cgroup-parent", parent)
	}
}

func (m *Manager) hostCgroup(ctx context.Context) (parent, path string, err error) {
	commander, ok := m.cfg.Driver().(runtime.NetworkCommander)
	if !ok {
		return "", "", errors.New("this node's runtime has no cgroup of its own to put a container below")
	}
	m.net.mu.Lock()
	driver := m.net.cgroupDriver
	m.net.mu.Unlock()
	if driver == "" {
		cli := commander.NetworkCommand()
		out, err := m.command(cli)(ctx, "", cli[0], "info", "--format", "{{.CgroupDriver}}")
		if err != nil {
			return "", "", fmt.Errorf("ask the runtime for its cgroup driver: %w: %s", err, strings.TrimSpace(out))
		}
		driver = strings.TrimSpace(out)
		m.net.mu.Lock()
		m.net.cgroupDriver = driver
		m.net.mu.Unlock()
	}
	return ccnet.EnsureHostCgroup(ctx, m.command(nil), m.cfg.HostRoot, driver == "systemd")
}

// ensureNetworkFor is ensureNetwork for spec: one on the node's network needs no
// other, only the filter.
func (m *Manager) ensureNetworkFor(ctx context.Context, driver runtime.Driver, spec proto.ComputeContainer) error {
	if spec.HostNetwork == nil {
		return m.ensureNetwork(ctx, driver)
	}
	m.refilter(ctx)
	if spec.Privileged {
		// Without the bridge Docker in the container does not start, and says so.
		if err := ccnet.EnsureInnerBridge(ctx, m.command(nil)); err != nil && ctx.Err() == nil {
			m.log.Warn("no bridge for Docker in a container on the node's network", "compute_container", spec.ID, "err", err)
		}
	}
	return ctx.Err()
}

// leftHostNetwork removes what a container on the node's network left there, once
// the last one is gone. It goes by what is on the node: the body of one that
// another took the place of no longer says where it was.
func (m *Manager) leftHostNetwork(ctx context.Context) {
	m.mu.Lock()
	for _, w := range m.workers {
		if w.spec.HostNetwork != nil { // a stopped one has them again when it starts
			m.mu.Unlock()
			return
		}
	}
	m.mu.Unlock()
	if err := ccnet.RemoveInnerBridges(ctx, m.command(nil)); err != nil {
		m.log.Warn("the bridges of Docker in a compute container stay", "err", err)
	}
	m.refilter(ctx)
}

// filterHost brings the rules for a container on the node's network to the policy
// p, or takes them away when the node has none. While one is still there that no
// body speaks of any more, being removed, they stay.
func (m *Manager) filterHost(ctx context.Context, run ccnet.Runner, p ccnet.Policy, reach func(proto.ComputeContainerReach) ccnet.Reach) error {
	spec, found := m.onHostNetwork()
	if !found {
		if ccnet.HostCgroupInUse(m.cfg.HostRoot) {
			return nil
		}
		if err := ccnet.EnsureHostFilter(ctx, run, p, nil); err != nil {
			m.log.Debug("the rules for a container on the node's network stay", "err", err) // they match nothing now
		}
		return nil
	}
	_, path, err := m.hostCgroup(ctx)
	if err != nil {
		return err
	}
	host := ccnet.Host{Reach: p.Reach, Cgroup: path}
	if spec.Reach != nil {
		host.Reach = reach(*spec.Reach)
	}
	for _, peer := range spec.HostNetwork.Peers {
		host.Peers = append(host.Peers, parsedAddresses(append([]string{peer.Address}, peer.NodeAddresses...))...)
	}
	return ccnet.EnsureHostFilter(ctx, run, p, &host)
}

// onHostNetwork is the compute container on the node's network, unless it is
// being deleted.
func (m *Manager) onHostNetwork() (proto.ComputeContainer, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.workers {
		if w.spec.HostNetwork != nil && w.spec.Desired == proto.ComputeContainerDesiredRunning {
			return w.spec, true
		}
	}
	for _, w := range m.workers { // one that is stopping still sends
		if w.spec.HostNetwork != nil && w.held != nil {
			return w.spec, true
		}
	}
	return proto.ComputeContainer{}, false
}

func parsedAddresses(list []string) []netip.Addr {
	var out []netip.Addr
	for _, s := range list {
		if addr, err := netip.ParseAddr(s); err == nil {
			out = append(out, addr.Unmap())
		}
	}
	return out
}

// peerFiles are the access files by which the peers log in to each other: a
// client configuration naming them, their host keys, and the key they all have.
func peerFiles(network proto.ComputeContainerHostNetwork) map[string]accessFile {
	var config, known strings.Builder
	path := func(name string) string { return proto.ComputeContainerAccessDir + "/" + name }
	for _, peer := range network.Peers {
		fmt.Fprintf(&config, "Host %s %s\n  HostName %s\n  Port %d\n  IdentityFile %s\n  UserKnownHostsFile %s\n  StrictHostKeyChecking yes\n",
			peer.Name, peer.Address, peer.Address, proto.ComputeContainerSSHPort, path(ccguest.FilePeerKey), path(ccguest.FileKnownHosts))
		fmt.Fprintf(&known, "[%s]:%d %s\n", peer.Address, proto.ComputeContainerSSHPort, strings.TrimSpace(peer.HostKey))
	}
	return map[string]accessFile{
		ccguest.FileSSHConfig: {config.String(), 0o644}, ccguest.FileKnownHosts: {known.String(), 0o644},
		// ssh refuses a private key others can read.
		ccguest.FilePeerKey: {network.PeerKey, 0o600}, ccguest.FileListen: {network.Address, 0o644},
	}
}
