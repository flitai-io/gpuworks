package computecontainers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// onHost makes spec one of two on their nodes' networks.
func onHost(spec proto.ComputeContainer) proto.ComputeContainer {
	spec.HostNetwork = &proto.ComputeContainerHostNetwork{Address: "10.0.0.11", RDMA: true, PeerKey: "PRIVATE\n", Peers: []proto.ComputeContainerPeer{
		{Name: "node-0", Address: "10.0.0.11", HostKey: "ssh-ed25519 AAA0", NodeAddresses: []string{"10.0.0.11", "192.168.0.11"}},
		{Name: "node-1", Address: "10.0.0.12", HostKey: "ssh-ed25519 AAA1", NodeAddresses: []string{"10.0.0.12", "192.168.0.12"}},
	}}
	return spec
}

// cgroupV2 is a node that uses it.
func cgroupV2(t *testing.T) func(*Config) {
	return func(c *Config) {
		base := filepath.Join(c.HostRoot, "sys/fs/cgroup")
		if err := os.MkdirAll(base, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, "cgroup.controllers"), []byte("cpu"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// loaded is the last load of the chain for a container on the node's network.
func (h *harness) loaded() string {
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	for _, input := range slices.Backward(h.host.restores) {
		if strings.Contains(input, "GPUWORKS-CC-HOST") {
			return input
		}
	}
	return ""
}

func TestAContainerOnTheNodesNetwork(t *testing.T) {
	h := newHarness(t, cgroupV2(t))
	h.m.ApplyUpdate(context.Background(), nil, &proto.ComputeContainerNetwork{Pool: "100.96.0.0/16", Machines: []string{"10.0.0.12", "10.0.0.40"}})
	spec := onHost(h.spec())
	h.apply(spec)
	if st := h.rec.state(t, proto.ComputeContainerRunning, ""); st.Unisolated != "" {
		t.Errorf("unisolated = %q", st.Unisolated)
	}
	cc := h.lastRun()
	args := strings.Join(cc.DockerArgs, " ")
	if !cc.HostNetwork || cc.Network != "" || !strings.Contains(args, "--device /dev/infiniband") ||
		!strings.Contains(args, "--cap-drop NET_RAW") || !strings.Contains(args, "--cgroup-parent /gpuworkscc") {
		t.Errorf("host network %v, network %q, arguments %s", cc.HostNetwork, cc.Network, args)
	}
	rules := h.loaded()
	peer, others := strings.Index(rules, "-d 192.168.0.12/32 -j RETURN"), strings.Index(rules, "-d 10.0.0.40/32 -j REJECT")
	if peer < 0 || others < peer {
		t.Errorf("rules:\n%s", rules)
	}

	config := h.accessFile(t, "ssh_config")
	if !strings.Contains(config, "Host node-1 10.0.0.12\n  HostName 10.0.0.12\n  Port 39022\n") ||
		h.accessFile(t, "known_hosts") != "[10.0.0.11]:39022 ssh-ed25519 AAA0\n[10.0.0.12]:39022 ssh-ed25519 AAA1\n" ||
		h.accessFile(t, "ssh_listen") != "10.0.0.11" || h.accessFile(t, "peer_key") != "PRIVATE\n" {
		t.Errorf("ssh_config:\n%s", config)
	}
	info, err := os.Stat(filepath.Join(h.cfg.StateDir, "compute_containers", "access", ccID, "peer_key"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the key's mode: %v %v", info, err)
	}

	// Another peer takes one's place while it runs.
	spec.HostNetwork = onHost(spec).HostNetwork
	spec.HostNetwork.Peers[1].Address, spec.HostNetwork.Peers[1].NodeAddresses = "10.0.0.13", []string{"10.0.0.13"}
	h.apply(spec)
	eventually(t, "the new peer", func() bool {
		return strings.Contains(h.loaded(), "-d 10.0.0.13/32 -j RETURN") && !strings.Contains(h.loaded(), "192.168.0.12") &&
			strings.Contains(h.accessFile(t, "ssh_config"), "Host node-1 10.0.0.13\n")
	})
	if h.runCount() != 1 {
		t.Errorf("runs = %d", h.runCount())
	}
}

func TestWithoutCgroupV2AContainerOnTheNodesNetworkSaysItIsNotIsolated(t *testing.T) {
	h := newHarness(t)
	h.apply(onHost(h.spec()))
	st := h.rec.state(t, proto.ComputeContainerRunning, "")
	if !strings.Contains(st.Unisolated, "cgroup v2") || slices.Contains(h.lastRun().DockerArgs, "--cgroup-parent") {
		t.Errorf("unisolated = %q, arguments %v", st.Unisolated, h.lastRun().DockerArgs)
	}
}

func TestAPreparedContainerWaitsForTheOthers(t *testing.T) {
	h := newHarness(t)
	spec := onHost(h.spec())
	spec.Image, spec.Prepare = "example/other:1", true
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerPrepared, "")
	time.Sleep(20 * time.Millisecond)
	if h.d.count("pull") != 1 || h.runCount() != 0 {
		t.Fatalf("pulls = %d, runs = %d", h.d.count("pull"), h.runCount())
	}
	spec.Prepare = false
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	// It says nothing about one that exists.
	spec.Prepare = true
	h.apply(spec)
	time.Sleep(20 * time.Millisecond)
	if !h.has() || h.runCount() != 1 {
		t.Errorf("runs = %d", h.runCount())
	}
}

func (h *harness) bridges() []string {
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	return slices.Clone(h.host.links)
}

func TestDockerInAPrivilegedContainerOnTheNodesNetworkHasABridgeOfItsOwn(t *testing.T) {
	h := newHarness(t, cgroupV2(t))
	spec := onHost(h.spec())
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	if got := h.bridges(); len(got) != 0 {
		t.Errorf("without privileges it has %v", got)
	}
	h = newHarness(t, cgroupV2(t))
	spec = onHost(h.spec())
	spec.Privileged = true
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	if got := h.bridges(); !slices.Equal(got, []string{"gwcc-docker"}) {
		t.Fatalf("the node has the bridges %v", got)
	}
	h.host.mu.Lock()
	h.host.links = append(h.host.links, "br-0123456789ab") // a network of Docker in it
	h.host.mu.Unlock()
	spec.Desired = proto.ComputeContainerDesiredDeleted
	h.apply(spec)
	h.rec.wait(t, "removed", func(st proto.ComputeContainerStatus) bool { return st.Removed })
	if got := h.bridges(); len(got) != 0 {
		t.Errorf("it left %v", got)
	}
}

// One that another took the place of is told of no host network any more, and is
// filtered all the same until its processes are gone.
func TestAReplacedContainerIsFilteredUntilItIsGone(t *testing.T) {
	h := newHarness(t, cgroupV2(t))
	spec := onHost(h.spec())
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	cgroup := filepath.Join(h.cfg.HostRoot, "sys/fs/cgroup/gpuworkscc")
	populated := func(is string) {
		if err := os.WriteFile(filepath.Join(cgroup, "cgroup.events"), []byte("populated "+is+"\nfrozen 0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	filtered := func() bool {
		h.host.mu.Lock()
		defer h.host.mu.Unlock()
		return slices.ContainsFunc(h.host.rules["OUTPUT"], func(s string) bool { return strings.Contains(s, "GPUWORKS-CC-HOST") })
	}
	populated("1")
	if !filtered() {
		t.Fatal("it is not filtered while it runs")
	}
	h.d.with(func() { h.d.fail["remove"] = errors.New("the runtime does not answer") })
	spec.HostNetwork, spec.Desired = nil, proto.ComputeContainerDesiredDeleted
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerDeleting, "")
	h.m.refilter(context.Background())
	if !filtered() {
		t.Error("the rules went before the container")
	}
	populated("0")
	h.d.with(func() { delete(h.d.fail, "remove") })
	h.rec.wait(t, "removed", func(st proto.ComputeContainerStatus) bool { return st.Removed })
	if filtered() {
		t.Error("the rules stay without a container")
	}
}
