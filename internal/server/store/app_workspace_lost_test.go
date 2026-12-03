package store

import (
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// A forced node delete's loss: each workspace of the node fails with
// WORKSPACE_NODE_LOST on no node, its cards and ports free, its snapshot in
// progress failed; the node's desired state no longer lists it, the image
// catalog no longer counts it; its record goes after the retention.
func TestLoseNodeAppWorkspaces(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	w, err := st.CreateAppWorkspace(newWorkspace("ws-000000000080", "dev", inst, a.ID, approw.WorkspaceCards{Indexes: []int{0}}))
	if err != nil {
		t.Fatal(err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceRunning, 1, 1)
	if _, err := st.RequestAppWorkspaceSnapshot(w.ID, approw.WorkspaceSnapshot{Name: "base"}); err != nil {
		t.Fatal(err)
	}
	ids, err := st.LoseNodeAppWorkspaces(a.ID, "node a was deleted with force")
	if err != nil || len(ids) != 1 || ids[0] != w.ID {
		t.Fatalf("lost = %v %v", ids, err)
	}
	got, err := st.AppWorkspaceByID(w.ID)
	if err != nil || got.NodeID != 0 || got.State != proto.WorkspaceFailed || got.Desired != proto.WorkspaceDesiredStopped ||
		got.Code != proto.ErrorWorkspaceNodeLost || len(got.Held) != 0 || len(got.Ports) != 0 ||
		got.Snapshot.State != approw.SnapshotFailed || got.Snapshot.Code != proto.ErrorWorkspaceNodeLost {
		t.Fatalf("lost workspace = %+v %v", got, err)
	}
	if rows, err := st.AppWorkspacesForNode(a.ID); err != nil || len(rows) != 0 {
		t.Fatalf("the node still lists = %+v %v", rows, err)
	}
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000c0001", inst, a.ID, 0)); err != nil {
		t.Fatalf("its card is still held: %v", err)
	}
	if counts, err := st.ImageReferenceCounts([]string{"example/dev:1"}); err != nil || counts["example/dev:1"] != 0 {
		t.Fatalf("image counts = %v %v", counts, err)
	}
	if ids, err := st.DeleteLostAppWorkspaces(time.Now().Add(-time.Hour), 10); err != nil || len(ids) != 0 {
		t.Fatalf("deleted within the retention = %v %v", ids, err)
	}
	if ids, err := st.DeleteLostAppWorkspaces(time.Now().Add(time.Hour), 10); err != nil || len(ids) != 1 {
		t.Fatalf("deleted past the retention = %v %v", ids, err)
	}
	if _, err := st.AppWorkspaceByID(w.ID); err == nil {
		t.Fatal("the record outlived its retention")
	}
}
