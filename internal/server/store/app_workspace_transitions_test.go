package store

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// What the user asked last decides: a start or a recreate of a workspace
// asked to stop is taken while its node is still stopping it; every start
// counts (its node's body changes); a report of an earlier start (a
// failure the start asked past) is dropped; a stopped report without the
// container does not mark the generation created; a snapshot being taken
// refuses a start and a recreate.
func TestWorkspaceTransitionsInFlight(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	w, err := st.CreateAppWorkspace(newWorkspace("ws-000000000070", "dev", inst, a.ID, approw.WorkspaceCards{}))
	if err != nil || w.StartSeq != 0 {
		t.Fatalf("created = %+v %v", w, err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceRunning, 1, 1)

	// A start while stopping: taken, and counted.
	if w, err = st.StopAppWorkspace(w.ID, "", ""); err != nil || w.State != proto.WorkspaceStopping {
		t.Fatalf("stopping = %+v %v", w, err)
	}
	w, err = st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID})
	if err != nil || w.Desired != proto.WorkspaceDesiredRunning || w.State != proto.WorkspacePending || w.StartSeq != 1 {
		t.Fatalf("start while stopping = %+v %v", w, err)
	}
	if _, err := st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID}); !errors.Is(err, approw.ErrWorkspaceState) {
		t.Fatalf("a start of a workspace asked to run: %v", err)
	}

	// A failure of the start before is dropped; one of this start lands.
	if err := st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: a.ID, ID: w.ID, State: proto.WorkspaceFailed, Generation: 1,
		Binding: 1, Start: 0, Code: proto.ErrorWorkspaceExited}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.AppWorkspaceByID(w.ID); got.State != proto.WorkspaceFailed {
		t.Fatalf("an older agent's failure (no start) = %+v", got)
	}
	if w, err = st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID}); err != nil || w.StartSeq != 2 {
		t.Fatalf("start of a failed workspace = %+v %v", w, err)
	}
	if err := st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: a.ID, ID: w.ID, State: proto.WorkspaceFailed, Generation: 1,
		Binding: 1, Start: 1, Code: proto.ErrorWorkspaceExited}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.AppWorkspaceByID(w.ID); got.State != proto.WorkspacePending {
		t.Fatalf("a failure of the start before = %+v", got)
	}
	if err := st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: a.ID, ID: w.ID, State: proto.WorkspaceRunning, Generation: 1,
		Binding: 1, Start: 2, Container: true}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.AppWorkspaceByID(w.ID); got.State != proto.WorkspaceRunning || !got.Created {
		t.Fatalf("running = %+v", got)
	}

	// A recreate while stopping: taken, still stopping until the node
	// reports the new generation, which it made no container of yet.
	if _, err := st.StopAppWorkspace(w.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	re := approw.WorkspaceRecreate{ID: w.ID, Image: "example/dev:2", PortStart: 28200, PortEnd: 28999}
	w, err = st.RecreateAppWorkspace(re)
	if err != nil || w.State != proto.WorkspaceStopping || w.Generation != 2 || w.Created {
		t.Fatalf("recreate while stopping = %+v %v", w, err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceStopped, 1, 1) // the old container stopped: another generation
	if got, _ := st.AppWorkspaceByID(w.ID); got.State != proto.WorkspaceStopping {
		t.Fatalf("the old generation's report = %+v", got)
	}
	if err := st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: a.ID, ID: w.ID, State: proto.WorkspaceStopped, Generation: 2,
		Binding: 1, Start: 2}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.AppWorkspaceByID(w.ID); got.State != proto.WorkspaceStopped || got.Created {
		t.Fatalf("stopped without a container = %+v", got)
	}

	// A snapshot being taken refuses a start and a recreate.
	report(t, st, a.ID, w.ID, proto.WorkspaceStopped, 2, 1)
	if _, err := st.RequestAppWorkspaceSnapshot(w.ID, approw.WorkspaceSnapshot{Name: "base"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID}); !errors.Is(err, approw.ErrWorkspaceState) {
		t.Fatalf("start while a snapshot is taken: %v", err)
	}
	if _, err := st.RecreateAppWorkspace(re); !errors.Is(err, approw.ErrWorkspaceState) {
		t.Fatalf("recreate while a snapshot is taken: %v", err)
	}
}
