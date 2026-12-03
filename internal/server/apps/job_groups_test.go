package apps

import (
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/bus"
)

// A group's long poll: the summary carries a marker; asked with another
// marker it answers at once, asked with the current one it waits until a
// run of the group changes (a run of another group does not end the wait)
// and answers with the same marker when the wait ends first.
func TestWaitJobRunGroupWaitsOnTheCurrentMarker(t *testing.T) {
	r, inst, _ := burnRig(t)
	create := func(group string, card int) string {
		t.Helper()
		req := runRequest(nil, r.a.UUID, card)
		req.Group = group
		run, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 1)
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	mine := create("suite-1", 0)
	theirs := create("suite-2", 1)
	g, err := r.svc.JobRunGroup(t.Context(), inst.ID, "suite-1")
	if err != nil || g.Marker == "" {
		t.Fatalf("group = %+v %v", g, err)
	}
	if again, _ := r.svc.JobRunGroup(t.Context(), inst.ID, "suite-1"); again.Marker != g.Marker {
		t.Fatalf("an unchanged group's marker moved: %q -> %q", g.Marker, again.Marker)
	}

	start := time.Now()
	if got, err := r.svc.WaitJobRunGroup(t.Context(), inst.ID, "suite-1", "abc", 30*time.Second); err != nil || got.Marker != g.Marker {
		t.Fatalf("another marker = %+v %v", got, err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("another marker waited %s", time.Since(start))
	}

	start = time.Now()
	if got, err := r.svc.WaitJobRunGroup(t.Context(), inst.ID, "suite-1", g.Marker, 300*time.Millisecond); err != nil || got.Marker != g.Marker {
		t.Fatalf("the wait's end = %+v %v", got, err)
	}
	if waited := time.Since(start); waited < 300*time.Millisecond {
		t.Fatalf("the current marker answered after %s, before the wait ended", waited)
	}

	type answer struct {
		g   dto.AppJobRunGroup
		err error
	}
	done := make(chan answer, 1)
	go func() {
		got, err := r.svc.WaitJobRunGroup(t.Context(), inst.ID, "suite-1", g.Marker, 30*time.Second)
		done <- answer{got, err}
	}()
	time.Sleep(100 * time.Millisecond)
	r.report(t, r.a, theirs, proto.AppJobRunning, nil)
	select {
	case a := <-done:
		t.Fatalf("another group's run ended the wait: %+v %v", a.g, a.err)
	case <-time.After(300 * time.Millisecond):
	}
	r.report(t, r.a, mine, proto.AppJobRunning, nil)
	select {
	case a := <-done:
		if a.err != nil || a.g.Marker == g.Marker || a.g.Counts[proto.AppJobRunning] != 1 {
			t.Fatalf("after the group's run changed = %+v %v", a.g, a.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the wait did not end when the group's run changed")
	}
}

// A waiter reads its group again only for a change of one of its runs or
// a run created; other runs' changes and other keys cost no read.
func TestGroupMayChange(t *testing.T) {
	runs := map[string]bool{approw.JobRunKey("jobrun-1"): true}
	for _, c := range []struct {
		ev   bus.Event
		want bool
	}{
		{bus.Event{Topic: approw.Topic, Key: approw.JobRunKey("jobrun-1"), Reason: approw.ChangeJobRunStatus}, true},
		{bus.Event{Topic: approw.Topic, Key: approw.JobRunKey("jobrun-1"), Reason: approw.ChangeJobRunDeleted}, true},
		{bus.Event{Topic: approw.Topic, Key: approw.JobRunKey("jobrun-2"), Reason: approw.ChangeJobRunCreated}, true},
		{bus.Event{Topic: approw.Topic, Key: approw.JobRunKey("jobrun-2"), Reason: approw.ChangeJobRunStatus}, false},
		{bus.Event{Topic: approw.Topic, Key: approw.JobRunKey("jobrun-2"), Reason: approw.ChangeJobRunDeleted}, false},
		{bus.Event{Topic: approw.Topic, Key: "instance-1", Reason: approw.ChangeStatus}, false},
		{bus.Event{Topic: approw.Topic, Key: approw.CatalogKey("burn"), Reason: approw.ChangeInstalled}, false},
	} {
		if got := groupMayChange(c.ev, runs); got != c.want {
			t.Errorf("%+v = %t, want %t", c.ev, got, c.want)
		}
	}
}
