package app

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// rankNode registers a node with cards of vendor that reports addr as its
// management address (none when addr is empty).
func rankNode(t *testing.T, st *store.Store, name, vendor, addr string) *store.Node {
	t.Helper()
	node, err := st.RegisterNode(name, store.HashToken(name), name)
	if err != nil {
		t.Fatal(err)
	}
	inv := proto.NetInventory{}
	if addr != "" {
		inv.Management = &proto.ManagementAddress{Interface: "eth0", IP: addr}
	}
	raw, _ := json.Marshal(inv)
	if err := st.DB().Model(&store.Node{}).Where("id = ?", node.ID).
		Updates(map[string]any{"network_inventory": string(raw), "gpu_vendor": vendor, "runtime_driver": "docker"}).Error; err != nil {
		t.Fatal(err)
	}
	return node
}

// The adapter plans the ranks of a run over the nodes in rank order with
// the network service: over the management network each rank advertises
// its management address with the network's selection; the form's groups
// come from the same resolution; a node without a network that may carry
// compute traffic, or one whose vendor runs no multi-node jobs, is refused
// with its code.
func TestJobRankPlannerUsesTheNetworkService(t *testing.T) {
	st, err := store.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	a := rankNode(t, st, "rank-a", "nvidia", "10.1.0.1")
	b := rankNode(t, st, "rank-b", "nvidia", "10.1.0.2")
	bare := rankNode(t, st, "rank-bare", "nvidia", "")
	amd := rankNode(t, st, "rank-amd", "amd", "10.1.0.4")
	p := jobRankPlanner{st: st, networks: network.New(st, network.ManagementOnly{})}

	plans, err := p.PlanRanks([]uint{b.ID, a.ID}, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []apps.RankPlan{
		{NodeID: b.ID, Address: "10.1.0.2", Env: map[string]string{"NCCL_SOCKET_IFNAME": "eth0", "GLOO_SOCKET_IFNAME": "eth0", "NCCL_IB_DISABLE": "1"}},
		{NodeID: a.ID, Address: "10.1.0.1", Env: map[string]string{"NCCL_SOCKET_IFNAME": "eth0", "GLOO_SOCKET_IFNAME": "eth0", "NCCL_IB_DISABLE": "1"}},
	}
	if !reflect.DeepEqual(plans, want) {
		t.Fatalf("plans = %+v", plans)
	}
	codeOf := func(err error) string {
		var p *messages.ProductError
		if errors.As(err, &p) {
			return p.Code()
		}
		return ""
	}
	if _, err := p.PlanRanks([]uint{a.ID, bare.ID}, true); codeOf(err) != messages.ErrorAppJobComputeGroup {
		t.Fatalf("a node without a network for compute traffic: %v", err)
	}
	if _, err := p.PlanRanks([]uint{a.ID, amd.ID}, true); codeOf(err) != messages.ErrorAppJobMultiNodeVendor {
		t.Fatalf("an amd node: %v", err)
	}
	if _, err := p.PlanRanks([]uint{a.ID, 9999}, true); err == nil {
		t.Fatal("a missing node was planned")
	}
	groups, info, err := p.NetworkGroups([]uint{a.ID, bare.ID, amd.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(groups, []apps.NetworkGroup{{Key: "management", Name: "management", Type: "host_ethernet"}}) {
		t.Fatalf("groups = %+v", groups)
	}
	if !reflect.DeepEqual(info[a.ID], apps.RankNode{Groups: []string{"management"}, VendorOK: true}) || len(info[bare.ID].Groups) != 0 ||
		!info[bare.ID].VendorOK || info[amd.ID].VendorOK {
		t.Fatalf("info = %+v", info)
	}
}
