package deployment

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestEffectiveStatesByIDDeduplicatesSkipsMissingAndPropagatesErrors(t *testing.T) {
	f := newListsFixture(t)
	stopped, err := createDeployment(f.st, &store.Deployment{
		Name: "stopped-dep", ModelID: f.modelID, NodeID: f.node.ID, Replicas: 1, State: store.DeployStopped,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Duplicate IDs and non-existent IDs (999999) are handled cleanly.
	states, err := EffectiveStatesByID(f.st, nil, []uint{f.dep.ID, f.dep.ID, 999999, stopped.ID, stopped.ID})
	if err != nil {
		t.Fatalf("EffectiveStatesByID: %v", err)
	}
	if len(states) != 2 || states[f.dep.ID] != "pulling" || states[stopped.ID] != "stopped" {
		t.Fatalf("states = %v, want pulling and stopped only", states)
	}

	// Real DB errors (such as a closed store) must be returned, not swallowed.
	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := EffectiveStatesByID(f.st, nil, []uint{f.dep.ID}); err == nil {
		t.Fatal("expected error from closed store, got nil")
	}
}
