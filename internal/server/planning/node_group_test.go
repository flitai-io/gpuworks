package planning

import (
	"errors"
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// groupNetworks are the networks of two nodes: a shared RDMA network and a
// storage network of the first alone.
type groupNetworks struct {
	Networks
	err error
}

var shared = netplan.Network{ID: 3, Name: "ib-a", Type: netplan.TypeHostRDMA}

func (n groupNetworks) ComputeGroup(nodes []store.Node) (netplan.Group, error) {
	group := netplan.Group{Network: shared, Ranks: map[uint]netplan.Resolved{}}
	for _, node := range nodes {
		group.Ranks[node.ID] = netplan.Resolved{NodeID: node.ID, Network: shared, Interface: "ib0", IP: map[uint]string{7: "10.20.0.7", 9: "10.20.0.9"}[node.ID], HCAs: []string{"mlx5_0:1"}}
	}
	return group, n.err
}

func (groupNetworks) Resolve(nodes []store.Node) (out netplan.Resolution, err error) {
	for _, n := range nodes {
		if n.ID < 20 {
			out = append(out, netplan.Resolved{NodeID: n.ID, Role: netplan.RoleCompute, Network: shared, Source: netplan.SourceNode})
		}
	}
	return out, nil
}

type groupRows map[uint]store.Node

func (r groupRows) NodesForGroup(ids []uint) (out []store.Node, err error) {
	for _, id := range ids {
		n, ok := r[id]
		if !ok {
			return nil, store.ErrNotFound
		}
		out = append(out, n)
	}
	return out, nil
}

func TestNodeGroupIsWhatEachNodeUses(t *testing.T) {
	rows := groupRows{}
	for id, name := range map[uint]string{7: "a", 9: "b"} {
		rows[id] = store.Node{ID: id, UUID: name, Name: name, GPUVendor: "nvidia"}
	}
	group, err := NodeGroups{rows, groupNetworks{}}.Of([]uint{9, 7})
	if err != nil {
		t.Fatal(err)
	}
	if len(group) != 2 || group[0].NodeID != 9 || group[0].Address != "10.20.0.9" || group[1].Address != "10.20.0.7" {
		t.Fatalf("not in the order asked for: %+v", group)
	}
	for _, n := range group {
		if !n.RDMA || n.Shared.Network.Name != "ib-a" || n.Env["NCCL_SOCKET_IFNAME"] != "ib0" || n.Env["NCCL_IB_HCA"] == "" {
			t.Errorf("%+v", n)
		}
	}
	if _, err := (NodeGroups{rows, groupNetworks{}}).Of([]uint{9, 8}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown node: %v", err)
	}
	mixed := &netplan.GroupError{Reason: netplan.ComputeMixed, Node: netplan.Node{Name: "a"}, Other: netplan.Node{Name: "b"}}
	var product *messages.ProductError
	if _, err := (NodeGroups{rows, groupNetworks{err: mixed}}).Of([]uint{9, 7}); !errors.As(err, &product) || product.Code() != messages.ErrorComputeNetworkMixed {
		t.Errorf("nodes with nothing in common: %v", err)
	}
}

func TestNodesAreSplitByTheNetworkTheyShare(t *testing.T) {
	management := `{"interfaces":[{"name":"eth0","addrs":["10.0.0.5/24"]}],"rdma_ports":[],"management":{"interface":"eth0","ip":"10.0.0.5"}}`
	rows := groupRows{7: {ID: 7}, 9: {ID: 9, NetworkInventory: management}, 21: {ID: 21, NetworkInventory: management}, 22: {ID: 22}}
	parts, err := NodeGroups{rows, groupNetworks{}}.Among([]uint{7, 9, 21, 22})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]uint{}
	for _, p := range parts {
		got[p.Network.Name] = p.Nodes
	}
	want := map[string][]uint{"ib-a": {7, 9}, netplan.ManagementName: {9, 21}}
	if !reflect.DeepEqual(got, want) || parts[len(parts)-1].Network.Name != netplan.ManagementName {
		t.Errorf("parts %+v, want %v", parts, want)
	}
}
