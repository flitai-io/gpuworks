package controller

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestAcquireLocalModelRecordsDirectoryConflict(t *testing.T) {
	f := newStorageControllerFixture(t)
	local, err := f.st.StorageByID(f.st.DefaultLocalStorageID())
	if err != nil {
		t.Fatal(err)
	}
	dep := f.deployment(t, local)
	parent, err := f.st.UpsertModel(&store.Model{Source: "local", SourceID: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(local.Path, filepath.Dir(relModelPath(f.model)))
	if _, err = f.st.RegisterModelFile(store.FileRef{ModelID: parent.ID, StorageID: local.ID, NodeID: f.node.ID}, path, 1); err != nil {
		t.Fatal(err)
	}
	if err = f.c.acquireLocalModel(context.Background(), f.node, dep, local, f.model, nil, nil); err != nil {
		t.Fatal(err)
	}
	events, err := f.st.DeploymentEvents(dep.ID, 10)
	if err != nil || len(events) == 0 || !strings.Contains(events[len(events)-1].Data, scheduler.ReasonPlacementRejected) || !strings.Contains(events[len(events)-1].Data, relModelPath(f.model)) {
		t.Fatalf("refusal: %+v %v", events, err)
	}
}
