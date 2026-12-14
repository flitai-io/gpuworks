package apps

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// endedRun creates a run on node a's card 0 and ends it (canceled, exit 143).
func endedRun(t *testing.T, r *rig, instID string) string {
	t.Helper()
	run, err := r.svc.CreateJobRun(t.Context(), instID, runRequest(nil, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.CancelJobRun(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	code := 143
	if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: r.a.ID, Status: proto.AppJobRunStatus{ID: run.ID, State: proto.AppJobCanceled, ExitCode: &code}}}); err != nil {
		t.Fatal(err)
	}
	return run.ID
}

// removalsOf counts the pushes to node uuid that remove run (or instance)
// id.
func removalsOf(r *rig, uuid, id string) int {
	n := 0
	for _, su := range r.nodes.pushed(uuid) {
		if slices.Contains(su.RemovedAppJobRuns, id) || slices.Contains(su.RemovedApps, id) {
			n++
		}
	}
	return n
}

// The leader's loop tells the nodes what deletions left on them: a deleted
// run's container once, after a send that failed is retried; a deleted
// instance's container with its ended runs'. The deleting request itself
// calls no node.
func TestTheLeadersLoopTellsNodesWhatDeletionsLeft(t *testing.T) {
	r, inst, _ := burnRig(t)
	retryAfter = 20 * time.Millisecond
	t.Cleanup(func() { retryAfter = 5 * time.Second })
	r.run(t)

	run := endedRun(t, r, inst.ID)
	r.nodes.mu.Lock()
	r.nodes.failPush[r.a.UUID] = true
	r.nodes.mu.Unlock()
	if err := r.svc.DeleteJobRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	if n := removalsOf(r, r.a.UUID, run); n != 0 {
		t.Fatalf("a failing node recorded %d removals", n)
	}
	r.nodes.mu.Lock()
	r.nodes.failPush[r.a.UUID] = false
	r.nodes.mu.Unlock()
	eventually(t, func() bool { return removalsOf(r, r.a.UUID, run) == 1 })
	time.Sleep(60 * time.Millisecond)
	if n := removalsOf(r, r.a.UUID, run); n != 1 {
		t.Fatalf("the run's removal was sent %d times", n)
	}

	other := endedRun(t, r, inst.ID)
	if err := r.svc.Delete(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		for _, su := range r.nodes.pushed(r.a.UUID) {
			if reflect.DeepEqual(su.RemovedApps, []string{inst.ID}) && reflect.DeepEqual(su.RemovedAppJobRuns, []string{other}) {
				return true
			}
		}
		return false
	})
}

// A node offline when the removals are sent is not told and nothing is
// kept for it: its full desired state no longer lists the containers. A
// node whose agent runs no jobs is told only of instances.
func TestRemovalsSkipOfflineNodesAndJobsOnNodesWithoutThem(t *testing.T) {
	r, inst, _ := burnRig(t)
	run := endedRun(t, r, inst.ID)
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = false
	r.nodes.mu.Unlock()
	if err := r.svc.DeleteJobRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.sendRemovals(); err != nil {
		t.Fatalf("an offline node is not a failure: %v", err)
	}
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = true
	r.nodes.mu.Unlock()
	before := len(r.nodes.pushed(r.a.UUID))
	if err := r.svc.sendRemovals(); err != nil {
		t.Fatal(err)
	}
	if got := len(r.nodes.pushed(r.a.UUID)); got != before {
		t.Fatalf("removals were kept for an offline node: %+v", r.nodes.pushed(r.a.UUID)[before:])
	}

	// Node b runs no jobs: of a run's rank and an instance there, only the
	// instance is told.
	r.svc.removals.addRuns([]approw.PrunedJobRun{{ID: "jobrun-000000000001", NodeID: r.b.ID}})
	r.svc.removals.addApp(r.b.ID, "app-000000000001")
	if err := r.svc.sendRemovals(); err != nil {
		t.Fatal(err)
	}
	pushed := r.nodes.pushed(r.b.UUID)
	if len(pushed) == 0 {
		t.Fatal("node b was not told")
	}
	last := pushed[len(pushed)-1]
	if !reflect.DeepEqual(last.RemovedApps, []string{"app-000000000001"}) || len(last.RemovedAppJobRuns) != 0 {
		t.Fatalf("node b was told %+v", last)
	}
}
