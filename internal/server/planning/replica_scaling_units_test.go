package planning

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

type stubNodeLookupStore struct {
	ScalingStore
	nodes map[uint]*store.Node
}

func (s stubNodeLookupStore) NodeByID(id uint) (*store.Node, error) {
	n, ok := s.nodes[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return n, nil
}

// Replicas < 1 must return REPLICAS_TOO_FEW even when place_on also names nodes.
func TestAutoReplicaUnitsChecksReplicasTooFewBeforePlaceOnLimit(t *testing.T) {
	dep := &store.Deployment{
		ID:      1,
		NNodes:  2,
		NodeIDs: "[1,2]",
	}
	scaling := Scaling{
		Store: stubNodeLookupStore{
			nodes: map[uint]*store.Node{
				1: {ID: 1, UUID: "node-1"},
				2: {ID: 2, UUID: "node-2"},
			},
		},
	}
	for _, replicas := range []int{0, -1} {
		_, err := scaling.AutoReplicaUnits(dep, replicas, []string{"node-1"}, nil)
		var se *ScaleError
		if !errors.As(err, &se) || se.Kind != ScaleInvalid {
			t.Fatalf("replicas=%d: err = %v, want *ScaleError(ScaleInvalid)", replicas, err)
		}
		var pe *messages.ProductError
		if !errors.As(err, &pe) || pe.Code() != messages.ErrorReplicasTooFew {
			t.Fatalf("replicas=%d: code = %v, want %s (err=%v)", replicas, pe, messages.ErrorReplicasTooFew, err)
		}
	}
}
