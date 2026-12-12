package apps

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// A run on one node canceled while its node pulls the image: the cancel
// reaches the node even when the bus hands it over as the status change
// that followed it (it coalesces a backlog by key), the node's canceled
// report ends the run canceled and its card is free again. A status change
// of a run that is not being canceled sends nothing.
func TestCanceledRunOnOneNodeIsSentItsCancel(t *testing.T) {
	r, inst, _ := burnRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 0)
	if err != nil {
		t.Fatal(err)
	}
	r.svc.jobEvent(approw.JobRunKey(run.ID), approw.ChangeJobRunCreated, map[string]bool{})
	r.report(t, r.a, run.ID, proto.AppJobPulling, nil)
	before := len(r.nodes.pushed(r.a.UUID))
	r.svc.jobEvent(approw.JobRunKey(run.ID), approw.ChangeJobRunStatus, map[string]bool{})
	if pushed := r.nodes.pushed(r.a.UUID); len(pushed) != before {
		t.Fatalf("a pull report sent the run again: %+v", pushed[before:])
	}

	canceling, err := r.svc.CancelJobRun(t.Context(), run.ID)
	if err != nil || canceling.State != proto.AppJobCanceling {
		t.Fatalf("cancel = %+v %v", canceling, err)
	}
	failed := map[string]bool{}
	r.svc.jobEvent(approw.JobRunKey(run.ID), approw.ChangeJobRunStatus, failed)
	pushed := r.nodes.pushed(r.a.UUID)
	if len(pushed) != before+1 || len(failed) != 0 {
		t.Fatalf("the cancel was not sent: %+v %v", pushed[before:], failed)
	}
	if body := pushed[len(pushed)-1].AppJobRuns[0]; body.ID != run.ID || !body.Cancel || body.Done {
		t.Fatalf("body = %+v", body)
	}

	// The node never created the container: it reports canceled, and the
	// run ends with its card free.
	r.report(t, r.a, run.ID, proto.AppJobCanceled, nil)
	got, err := r.svc.JobRun(t.Context(), run.ID)
	if err != nil || got.State != proto.AppJobCanceled || got.FinishedAt == nil || got.Cancelable {
		t.Fatalf("after the node's report = %+v %v", got, err)
	}
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 0); err != nil {
		t.Fatalf("the canceled run's card is still held: %v", err)
	}
	before = len(r.nodes.pushed(r.a.UUID))
	r.svc.jobEvent(approw.JobRunKey(run.ID), approw.ChangeJobRunStatus, map[string]bool{})
	if pushed := r.nodes.pushed(r.a.UUID); len(pushed) != before {
		t.Fatalf("an ended run was sent again: %+v", pushed[before:])
	}
}
