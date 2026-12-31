package computecontainer

import (
	"context"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// networkFleet is three nodes; a method the test does not expect panics on the
// nil interface.
type networkFleet struct {
	Store
	Nodes
	away   string
	denied []string
	sets   []uint
	told   map[string]*proto.ComputeContainerNetwork
}

func (f *networkFleet) ComputeContainerPolicy() ccrow.Policy {
	return ccrow.Policy{DenyNetworks: f.denied}
}
func (f *networkFleet) SetsAcrossTenants(string) ([]string, error) { return nil, nil }
func (f *networkFleet) SetNodesAcrossTenants() ([]uint, error)     { return f.sets, nil }
func (f *networkFleet) HasCap(node, _ string) bool                 { return node != f.away }
func (f *networkFleet) PushToNode(node string, u proto.StateUpdate) error {
	f.told[node] = u.ComputeContainerNetwork
	return nil
}
func (f *networkFleet) ComputeContainerNodes(context.Context) ([]ccrow.Node, error) {
	return []ccrow.Node{{ID: 1, UUID: "b"}, {ID: 2, UUID: "c"}, {ID: 3, UUID: "d"}}, nil
}

func TestChangedDeniedNetworksReachEveryConnectedNode(t *testing.T) {
	f := &networkFleet{told: map[string]*proto.ComputeContainerNetwork{}, away: "c"}
	s := New(Config{Store: f, Nodes: f, ServerPorts: func() []int { return nil }, NodeAddresses: func(ids []uint) (map[uint][]string, error) {
		return map[uint][]string{ids[0]: {"10.1.0.7", "10.0.0.7"}}, nil
	}})
	var told *proto.ComputeContainerNetwork
	s.networksChanged(t.Context(), &told)
	s.networksChanged(t.Context(), &told)
	if len(f.told) != 0 {
		t.Fatalf("nothing changed, %d nodes were told", len(f.told))
	}
	for _, denied := range [][]string{{"10.0.0.0/8"}, {}} {
		clear(f.told)
		f.denied = denied
		s.networksChanged(t.Context(), &told)
		if len(f.told) != 2 || f.told["b"] == nil || f.told["d"] == nil {
			t.Fatalf("denying %v was told to %d nodes, want b and d", denied, len(f.told))
		}
		if got := f.told["b"].Deny; !slices.Equal(got, denied) {
			t.Errorf("node b is told to deny %v, want %v", got, denied)
		}
	}
	clear(f.told)
	f.sets = []uint{3}
	s.networksChanged(t.Context(), &told)
	if len(f.told) != 2 || !slices.Equal(f.told["b"].Machines, []string{"10.0.0.7", "10.1.0.7"}) {
		t.Errorf("a new set's node was told to %d nodes, b hears %v", len(f.told), f.told["b"])
	}
}
