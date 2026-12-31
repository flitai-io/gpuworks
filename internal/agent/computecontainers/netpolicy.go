package computecontainers

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/ccnet"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// commandTimeout bounds one network or filter command.
const commandTimeout = 30 * time.Second

// netKeeper is the state of the compute containers' network and packet filter.
type netKeeper struct {
	op   sync.Mutex // one network or filter operation at a time
	kick chan struct{}

	mu         sync.Mutex
	policy     proto.ComputeContainerNetwork
	networked  bool // the network was seen since the last failed create or start
	tried      bool // the filter was applied or failed once
	unisolated string
	// hostUnisolated is why the rules for containers on the node's own network
	// are not in force.
	hostUnisolated string
	// cgroupDriver is the runtime's, "" until asked for.
	cgroupDriver string
}

func hostCommand(ctx context.Context, stdin, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (m *Manager) setPolicy(p proto.ComputeContainerNetwork) {
	m.net.mu.Lock()
	changed := !reflect.DeepEqual(m.net.policy, p)
	m.net.policy = p
	m.net.mu.Unlock()
	if changed {
		m.net.changed()
	}
}

// changed has keepFilter apply the filter now.
func (n *netKeeper) changed() {
	select {
	case n.kick <- struct{}{}:
	default:
	}
}

// keepFilter applies the filter on every change of policy and once every
// FilterEvery while any compute container exists: a firewall reload drops the rules.
func (m *Manager) keepFilter() {
	tick := time.NewTicker(m.cfg.FilterEvery)
	defer tick.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.net.kick:
		case <-tick.C:
		}
		if len(m.IDs()) > 0 {
			m.net.op.Lock()
			m.applyFilterLocked(m.ctx)
			m.net.op.Unlock()
		}
	}
}

// applyFilterLocked brings the filter to the policy and records why the
// containers are not isolated, if they are not. The caller holds net.op.
func (m *Manager) applyFilterLocked(ctx context.Context) {
	m.net.mu.Lock()
	policy := m.net.policy
	m.net.mu.Unlock()
	var problems []string
	prefixes := func(list []string) (out []netip.Prefix) {
		for _, cidr := range list {
			prefix, err := netip.ParsePrefix(cidr)
			if err != nil || !prefix.Addr().Is4() {
				problems = append(problems, fmt.Sprintf("the network %q is not an IPv4 prefix", cidr))
				continue
			}
			out = append(out, prefix)
		}
		return out
	}
	reach := func(r proto.ComputeContainerReach) ccnet.Reach {
		return ccnet.Reach{Allow: prefixes(r.Allow), Deny: prefixes(r.Deny)}
	}
	p := ccnet.Policy{NodePorts: policy.NodePorts, Reach: reach(policy.ComputeContainerReach), Own: map[netip.Addr]ccnet.Reach{}, Machines: parsedAddresses(policy.Machines)}
	own := m.ownReach()
	addresses, err := m.addresses(ctx, slices.Sorted(maps.Keys(own)))
	if err != nil {
		problems = append(problems, err.Error())
	}
	for name, addr := range addresses {
		p.Own[addr] = reach(own[name])
	}
	run := m.command(nil)
	p.Resolvers = ccnet.Resolvers(ctx, run)
	if err := ccnet.EnsureFilter(ctx, run, p); err != nil {
		if ctx.Err() != nil {
			return
		}
		problems = append(problems, err.Error())
	}
	if err := ccnet.IsolatePorts("/"); err != nil {
		problems = append(problems, err.Error())
	}
	hostErr := m.filterHost(ctx, run, p, reach)
	if ctx.Err() != nil {
		return
	}
	reason, hostReason := boundMessage(strings.Join(problems, "; ")), ""
	if hostErr != nil {
		hostReason = boundMessage(hostErr.Error())
	}
	m.net.mu.Lock()
	changed := m.net.unisolated != reason || m.net.hostUnisolated != hostReason
	m.net.unisolated, m.net.hostUnisolated, m.net.tried = reason, hostReason, true
	m.net.mu.Unlock()
	if !changed {
		return
	}
	if reason != "" {
		m.log.Warn("compute containers are not isolated", "reason", reason)
	}
	if hostReason != "" {
		m.log.Warn("compute containers on the node's network are not isolated", "reason", hostReason)
	}
	m.mu.Lock()
	for _, w := range m.workers {
		w.wake()
	}
	m.mu.Unlock()
}

// ownReach are, by container name, the compute containers whose reach is not
// the site's.
func (m *Manager) ownReach() map[string]proto.ComputeContainerReach {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]proto.ComputeContainerReach{}
	for id, w := range m.workers {
		if w.spec.Reach != nil {
			out[ContainerName(id)] = *w.spec.Reach
		}
	}
	return out
}

func (m *Manager) addresses(ctx context.Context, names []string) (map[string]netip.Addr, error) {
	commander, ok := m.cfg.Driver().(runtime.NetworkCommander)
	if len(names) == 0 || !ok {
		return nil, nil
	}
	cli := commander.NetworkCommand()
	return ccnet.Addresses(ctx, m.command(cli), cli[0], names)
}

// command runs commands on the node, each for commandTimeout at most; cli is
// how the runtime's own is called.
func (m *Manager) command(cli []string) ccnet.Runner {
	return func(ctx context.Context, stdin, name string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		if len(cli) > 0 && name == cli[0] {
			args = append(append([]string(nil), cli[1:]...), args...)
		}
		return m.cfg.Command(ctx, stdin, name, args...)
	}
}

// ensureNetwork puts the network and the filter in place before a container
// runs. A failed filter does not stop the container; a failed network does.
func (m *Manager) ensureNetwork(ctx context.Context, driver runtime.Driver) error {
	commander, ok := driver.(runtime.NetworkCommander)
	if !ok {
		return &failure{proto.ErrorComputeContainerRuntimeUnsupported, "this node's runtime cannot manage container networks"}
	}
	m.net.op.Lock()
	defer m.net.op.Unlock()
	m.net.mu.Lock()
	networked, policy := m.net.networked, m.net.policy
	m.net.mu.Unlock()
	if !networked {
		pool, _ := netip.ParsePrefix(policy.Pool) // none is refused when it is needed
		command := commander.NetworkCommand()
		run := m.command(command)
		ensure := func() error { return ccnet.EnsureNetwork(ctx, run, command[0], pool) }
		if cni, ok := driver.(runtime.CNINetworker); ok {
			ensure = func() error { return ccnet.EnsureCNINetwork(ctx, run, command[0], cni.CNIConfigFile, pool) }
		}
		if err := ensure(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return &failure{proto.ErrorComputeContainerNetwork, boundMessage(err.Error())}
		}
		m.net.mu.Lock()
		m.net.networked = true
		m.net.mu.Unlock()
	}
	m.applyFilterLocked(ctx)
	return ctx.Err()
}

// forgetNetwork makes the next container look for the network again.
func (m *Manager) forgetNetwork() {
	m.net.mu.Lock()
	m.net.networked = false
	m.net.mu.Unlock()
}

// unisolated is why the rules for spec are not in force, applying them first if
// they never were: a status never claims isolation nobody tried.
func (m *Manager) unisolated(ctx context.Context, spec proto.ComputeContainer) string {
	m.net.mu.Lock()
	tried := m.net.tried
	m.net.mu.Unlock()
	if !tried {
		m.net.op.Lock()
		m.applyFilterLocked(ctx)
		m.net.op.Unlock()
	}
	m.net.mu.Lock()
	defer m.net.mu.Unlock()
	if spec.HostNetwork != nil {
		return m.net.hostUnisolated
	}
	return m.net.unisolated
}

// refilter applies the filter again after a container started: its port of the
// bridge is new, and a CNI plugin puts its chain on top of the parent chain when
// it sets the first one up.
func (m *Manager) refilter(ctx context.Context) {
	m.net.op.Lock()
	defer m.net.op.Unlock()
	m.applyFilterLocked(ctx)
}
