package planning

import (
	"errors"
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func jobNodes(t *testing.T, vendor string) []store.Node {
	t.Helper()
	a, b := peersNode(t, 1, "gb10-1", gb10Inventory(51)), peersNode(t, 2, "gb10-2", gb10Inventory(52))
	a.GPUVendor, b.GPUVendor = vendor, vendor
	a.RuntimeDriver, b.RuntimeDriver = "docker", "docker"
	return []store.Node{*a, *b}
}

func roceGroup(nodes []store.Node) netplan.Group {
	network := netplan.Network{ID: 7, Name: "roce", Type: netplan.TypeHostRDMA}
	group := netplan.Group{Network: network, Ranks: map[uint]netplan.Resolved{}}
	for i, node := range nodes {
		ip := []string{"192.168.177.51", "192.168.177.52"}[i]
		group.Ranks[node.ID] = netplan.Resolved{NodeID: node.ID, Network: network, Interface: "enp1s0f1np1", IP: ip,
			HCAs: []string{"rocep1s0f1:1", "roceP2p1s0f1:1"}, LinkLayer: netplan.LinkLayerRoCE}
	}
	return group
}

// The ranks of a job run get what a multi-node deployment's ranks get on
// the same network: the address GroupPeers gives them, the collective
// library's network selection and the RDMA container options.
func TestPlanJobRanksOnAHostRDMANetwork(t *testing.T) {
	nodes := jobNodes(t, accelerator.VendorNVIDIA)
	var asked []uint
	group := func(ns []store.Node) (netplan.Group, error) {
		for _, n := range ns {
			asked = append(asked, n.ID)
		}
		return roceGroup(ns), nil
	}
	ranks, err := PlanJobRanks(nodes, group, true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(asked, []uint{1, 2}) {
		t.Fatalf("the group was asked for %v", asked)
	}
	wantEnv := map[string]string{
		"NCCL_SOCKET_IFNAME": "enp1s0f1np1", "GLOO_SOCKET_IFNAME": "enp1s0f1np1", "NCCL_IB_DISABLE": "0", "NCCL_NET": "IB",
		"NCCL_IB_HCA": "rocep1s0f1:1,roceP2p1s0f1:1", "UCX_NET_DEVICES": "rocep1s0f1:1",
	}
	wantArgs := []string{"--device", "/dev/infiniband", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK"}
	if len(ranks) != 2 || ranks[0].NodeID != 1 || ranks[0].Address != "192.168.177.51" || ranks[1].Address != "192.168.177.52" ||
		!reflect.DeepEqual(ranks[0].Env, wantEnv) || !reflect.DeepEqual(ranks[1].DockerArgs, wantArgs) {
		t.Fatalf("ranks = %+v", ranks)
	}
}

// Over the management network the ranks advertise their management
// addresses and NCCL is kept off InfiniBand; no container options.
func TestPlanJobRanksOverTheManagementNetwork(t *testing.T) {
	nodes := jobNodes(t, accelerator.VendorNVIDIA)
	group := func(ns []store.Node) (netplan.Group, error) {
		return netplan.Group{Network: netplan.Management(), Ranks: map[uint]netplan.Resolved{
			1: {NodeID: 1, Network: netplan.Management(), Source: netplan.SourceManagement, Interface: "eno1", IP: "10.0.0.51"},
			2: {NodeID: 2, Network: netplan.Management(), Source: netplan.SourceManagement, Interface: "eno1", IP: "10.0.0.52"},
		}}, nil
	}
	ranks, err := PlanJobRanks(nodes, group, true)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"NCCL_SOCKET_IFNAME": "eno1", "GLOO_SOCKET_IFNAME": "eno1", "NCCL_IB_DISABLE": "1"}
	if ranks[1].Address != "10.0.0.52" || !reflect.DeepEqual(ranks[1].Env, want) || ranks[1].DockerArgs != nil {
		t.Fatalf("ranks = %+v", ranks)
	}
}

// Refusals, each a product error: nodes on different networks; a vendor
// whose job runs do not span nodes (unless the ranks hold no card); a
// network the cards cannot use (CheckGroupNetwork, here udocker on host
// RDMA); a rank without an address.
func TestPlanJobRanksRefusals(t *testing.T) {
	mismatch := func([]store.Node) (netplan.Group, error) {
		return netplan.Group{}, &netplan.GroupError{Reason: netplan.ComputeMismatch, Node: netplan.Node{Name: "gb10-1"}, Other: netplan.Node{Name: "gb10-2"}, Network: "roce-a", Expected: "roce-b"}
	}
	_, err := PlanJobRanks(jobNodes(t, accelerator.VendorNVIDIA), mismatch, true)
	var product *messages.ProductError
	if !errors.As(err, &product) || product.Code() != messages.ErrorAppJobComputeGroup ||
		!reflect.DeepEqual(product.Params(), map[string]any{"reason": "mismatch", "node": "gb10-1", "other": "gb10-2", "network": "roce-a", "expected": "roce-b"}) {
		t.Fatalf("different networks: %v", err)
	}
	roce := func(ns []store.Node) (netplan.Group, error) { return roceGroup(ns), nil }
	_, err = PlanJobRanks(jobNodes(t, accelerator.VendorAMD), roce, true)
	if !errors.As(err, &product) || product.Code() != messages.ErrorAppJobMultiNodeVendor || product.Params()["vendor"] != accelerator.VendorAMD {
		t.Fatalf("amd: %v", err)
	}
	if _, err := PlanJobRanks(jobNodes(t, accelerator.VendorAMD), roce, false); err != nil {
		t.Fatalf("a CPU-only run on amd nodes: %v", err)
	}
	udocker := jobNodes(t, accelerator.VendorNVIDIA)
	udocker[1].RuntimeDriver = "udocker"
	_, err = PlanJobRanks(udocker, roce, true)
	if !errors.As(err, &product) || product.Code() != messages.ErrorComputeNetworkRuntime {
		t.Fatalf("udocker on host RDMA: %v", err)
	}
	failing := errors.New("catalog unreadable")
	if _, err := PlanJobRanks(jobNodes(t, accelerator.VendorNVIDIA), func([]store.Node) (netplan.Group, error) { return netplan.Group{}, failing }, true); !errors.Is(err, failing) {
		t.Fatalf("a failing group: %v", err)
	}
	noAddr := func(ns []store.Node) (netplan.Group, error) {
		g := roceGroup(ns)
		r := g.Ranks[2]
		r.IP = ""
		g.Ranks[2] = r
		return g, nil
	}
	bare := jobNodes(t, accelerator.VendorNVIDIA)
	bare[1].Hostname, bare[1].NetworkInventory = "", ""
	if _, err := PlanJobRanks(bare, noAddr, true); !errors.As(err, &product) || product.Code() != messages.ErrorAppJobComputeGroup {
		t.Fatalf("a rank without an address: %v", err)
	}
}

// The form's groups: one per compute network, and the management network
// for the nodes whose management network may carry compute traffic.
func TestJobNetworkGroups(t *testing.T) {
	nodes := jobNodes(t, accelerator.VendorNVIDIA)
	third := peersNode(t, 3, "plain", proto.NetInventory{Management: &proto.ManagementAddress{Interface: "eth0", IP: "10.0.0.3"}})
	third.ManagementRolesOff = `["compute"]`
	nodes = append(nodes, *third)
	roce := netplan.Network{ID: 7, Name: "roce", Type: netplan.TypeHostRDMA}
	resolved := netplan.Resolution{
		{NodeID: 1, Role: netplan.RoleCompute, Network: roce, Source: netplan.SourceNode},
		{NodeID: 2, Role: netplan.RoleCompute, Network: netplan.Management(), Source: netplan.SourceManagement},
	}
	groups, byNode := JobNetworkGroups(nodes, resolved)
	want := []JobNetworkGroup{{Key: "network-7", Name: "roce", Type: netplan.TypeHostRDMA}, {Key: "management", Name: "management", Type: netplan.TypeHostEthernet}}
	if !reflect.DeepEqual(groups, want) {
		t.Fatalf("groups = %+v", groups)
	}
	if !reflect.DeepEqual(byNode[1], []string{"network-7", "management"}) || !reflect.DeepEqual(byNode[2], []string{"management"}) || len(byNode[3]) != 0 {
		t.Fatalf("by node = %+v", byNode)
	}
}
