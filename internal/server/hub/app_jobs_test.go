package hub

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

func jobStatus(t *testing.T, st proto.AppJobRunStatus) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A run's report is persisted off the read loop with its exit code, its pull
// progress kept in memory while pulling; a malformed one is dropped; one from
// another node does not land.
func TestStatusAppJobIsPersistedWithItsExitCode(t *testing.T) {
	h, sess, _, inst := appsHub(t, proto.CapApps, proto.CapAppJobs)
	if _, err := h.store.CreateAppJobRun(approw.NewJobRun{ID: "jobrun-0123456789ab", InstanceID: inst.ID, App: "web", Job: "burn", NodeID: sess.nodeID}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.RunNodeQueues(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	wait := func(cond func(approw.JobRun) bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			run, err := h.store.AppJobRunByID("jobrun-0123456789ab")
			if err == nil && cond(run) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("run = %+v, %v", run, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	sess.handle(proto.Envelope{T: proto.TStatusAppJob, D: jobStatus(t, proto.AppJobRunStatus{ID: "jobrun-0123456789ab", State: proto.AppJobPulling, Progress: 0.5})})
	if p, ok := h.AppProgress("jobrun-0123456789ab"); !ok || p != 0.5 {
		t.Fatalf("progress = %v %v", p, ok)
	}
	wait(func(r approw.JobRun) bool { return r.State == proto.AppJobPulling })
	code := 3
	sess.handle(proto.Envelope{T: proto.TStatusAppJob, D: jobStatus(t, proto.AppJobRunStatus{ID: "jobrun-0123456789ab", State: proto.AppJobFailed, ExitCode: &code, Code: proto.ErrorAppJobExited, Message: "exited 3"})})
	wait(func(r approw.JobRun) bool {
		return r.State == proto.AppJobFailed && r.ExitCode != nil && *r.ExitCode == 3 && r.Code == proto.ErrorAppJobExited
	})
	if _, ok := h.AppProgress("jobrun-0123456789ab"); ok {
		t.Fatal("progress kept after the pull")
	}
	sess.handle(proto.Envelope{T: proto.TStatusAppJob, D: json.RawMessage(`{"id":"app-0123456789ab","state":"running"}`)})
	sess.handle(proto.Envelope{T: proto.TStatusAppJob, D: json.RawMessage(`not json`)})
}

// A job's last progress, sent with a running report, is not lost when its
// final report (which carries no progress: the file did not change since)
// supersedes it before the queue applied it; a report of another node
// takes no progress from it.
func TestFinalReportKeepsTheProgressItSupersedes(t *testing.T) {
	h, sess, _, inst := appsHub(t, proto.CapApps, proto.CapAppJobs)
	const id = "jobrun-0123456789ac"
	if _, err := h.store.CreateAppJobRun(approw.NewJobRun{ID: id, InstanceID: inst.ID, App: "web", Job: "burn", NodeID: sess.nodeID}); err != nil {
		t.Fatal(err)
	}
	last := `{"schema":1,"step":147,"total":147,"message":{"en":"Finished 147/147 steps"}}`
	code := 0
	sess.handle(proto.Envelope{T: proto.TStatusAppJob, D: jobStatus(t, proto.AppJobRunStatus{ID: id, State: proto.AppJobRunning, ProgressFile: []byte(last)})})
	sess.handle(proto.Envelope{T: proto.TStatusAppJob, D: jobStatus(t, proto.AppJobRunStatus{ID: id, State: proto.AppJobSucceeded, ExitCode: &code})})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.RunNodeQueues(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(5 * time.Second)
	for {
		run, err := h.store.AppJobRunByID(id)
		if err == nil && run.State == proto.AppJobSucceeded {
			if p := run.Ranks[0].Progress; p == nil || p.Step == nil || *p.Step != 147 || p.Message.EN != "Finished 147/147 steps" {
				t.Fatalf("progress = %+v", p)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run = %+v, %v", run, err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	older := approw.JobRunReport{NodeID: 1, Status: proto.AppJobRunStatus{ID: id, State: proto.AppJobRunning, ProgressFile: []byte(last)}}
	if got := supersedeJobRunReport(older, approw.JobRunReport{NodeID: 2, Status: proto.AppJobRunStatus{ID: id, State: proto.AppJobRunning}}); got.Status.ProgressFile != nil || got.NodeID != 2 {
		t.Fatalf("another node's report = %+v", got)
	}
	own := []byte(`{"schema":1,"step":1}`)
	if got := supersedeJobRunReport(older, approw.JobRunReport{NodeID: 1, Status: proto.AppJobRunStatus{ID: id, State: proto.AppJobFailed, ProgressFile: own}}); string(got.Status.ProgressFile) != string(own) {
		t.Fatalf("a newer progress was replaced: %q", got.Status.ProgressFile)
	}
}

// The ranks of a run over several nodes report under the run's ID: one
// node's report never replaces another node's that still waits, so every
// rank's final state is recorded.
func TestReportsOfOneRunFromTwoNodesBothWait(t *testing.T) {
	_, sess, _, _ := appsHub(t, proto.CapApps, proto.CapAppJobs)
	const id = "jobrun-0123456789ad"
	code := 0
	q := sess.hub.apps.jobQueue
	first := sess.NodeUUID
	sess.handle(proto.Envelope{T: proto.TStatusAppJob, D: jobStatus(t, proto.AppJobRunStatus{ID: id, State: proto.AppJobSucceeded, ExitCode: &code})})
	sess.NodeUUID = "another-node"
	t.Cleanup(func() { sess.NodeUUID = first })
	sess.handle(proto.Envelope{T: proto.TStatusAppJob, D: jobStatus(t, proto.AppJobRunStatus{ID: id, State: proto.AppJobRunning})})
	sess.handle(proto.Envelope{T: proto.TStatusAppJob, D: jobStatus(t, proto.AppJobRunStatus{ID: id, State: proto.AppJobSucceeded, ExitCode: &code})})
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) != 2 {
		t.Fatalf("pending = %d reports, want one per node", len(q.pending))
	}
	if r, ok := q.pending[jobRunQueueKey(id, first)]; !ok || r.Status.State != proto.AppJobSucceeded {
		t.Fatalf("the first node's final report = %+v, %v", r, ok)
	}
}

// A node's full desired state carries its job runs only for an agent that
// runs them; a failure to render them fails the replay rather than send a
// state without them (the agent would remove their containers).
func TestFillAppJobRunsFitsTheAgent(t *testing.T) {
	run := proto.AppJobRun{ID: "jobrun-0123456789ab", Instance: "app-0123456789ab", App: "web", Job: "burn", GPUIndexes: []int{0}}
	for _, tc := range []struct {
		name string
		caps []string
		runs int
	}{
		{"apps without jobs", []string{proto.CapApps}, 0},
		{"jobs", []string{proto.CapApps, proto.CapAppJobs}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, sess, _, _ := appsHub(t, tc.caps...)
			var ds proto.DesiredState
			if err := sess.fillAppJobRuns(sess.nodeID, &ds); err != nil || ds.AppJobRuns != nil {
				t.Fatalf("unwired = %+v %v", ds.AppJobRuns, err)
			}
			h.SetAppJobRuns(func(nodeID uint) ([]proto.AppJobRun, error) {
				if nodeID != sess.nodeID {
					t.Fatalf("rendered node %d", nodeID)
				}
				return []proto.AppJobRun{run}, nil
			})
			if err := sess.fillAppJobRuns(sess.nodeID, &ds); err != nil || len(ds.AppJobRuns) != tc.runs {
				t.Fatalf("runs = %+v %v", ds.AppJobRuns, err)
			}
		})
	}
	h, sess, _, _ := appsHub(t, proto.CapApps, proto.CapAppJobs)
	h.SetAppJobRuns(func(uint) ([]proto.AppJobRun, error) { return nil, errors.New("store down") })
	if err := sess.fillAppJobRuns(sess.nodeID, &proto.DesiredState{}); err == nil {
		t.Fatal("a failed render did not fail the replay")
	}
}

// A workspace's reports wait one per workspace and node, as a run's: a
// node that no longer holds it never replaces the holder's pending report.
func TestWorkspaceReportsFromTwoNodesBothWait(t *testing.T) {
	_, sess, _, _ := appsHub(t, proto.CapApps, proto.CapAppWorkspaces)
	const id = "ws-0123456789ab"
	q := sess.hub.apps.ws.queue
	first := sess.NodeUUID
	status := func(state string) json.RawMessage {
		raw, err := json.Marshal(proto.AppWorkspaceStatus{ID: id, State: state, Generation: 1, Binding: 1})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	sess.handle(proto.Envelope{T: proto.TStatusAppWorkspace, D: status(proto.WorkspaceFailed)})
	sess.NodeUUID = "another-node"
	t.Cleanup(func() { sess.NodeUUID = first })
	sess.handle(proto.Envelope{T: proto.TStatusAppWorkspace, D: status(proto.WorkspaceRunning)})
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) != 2 {
		t.Fatalf("pending = %d reports, want one per node", len(q.pending))
	}
	if r, ok := q.pending[jobRunQueueKey(id, first)]; !ok || r.State != proto.WorkspaceFailed {
		t.Fatalf("the first node's report = %+v, %v", r, ok)
	}
}
