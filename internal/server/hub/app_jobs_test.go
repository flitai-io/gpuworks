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
