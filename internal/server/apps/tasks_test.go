package apps

import (
	"reflect"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/tasks"
)

// taskRuns is a burn rig with runs in each state, made through the service
// and the node's reports: three ended on card 2 (succeeded, failed with an
// exit code, canceled), and three in progress (pending on card 0, running
// on card 1, canceling on card 2), oldest first.
type taskRuns struct {
	*rig
	inst                        dto.AppInstance
	ok, failed, canceled        string
	pending, running, canceling string
	all                         []string
	started                     time.Time
	failExit                    int
}

func newTaskRuns(t *testing.T) *taskRuns {
	t.Helper()
	r, inst, _ := burnRig(t)
	tr := &taskRuns{rig: r, inst: inst, started: time.Now().UTC(), failExit: 3}
	create := func(card int) string {
		t.Helper()
		run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, card), 0)
		if err != nil {
			t.Fatal(err)
		}
		tr.all = append(tr.all, run.ID)
		time.Sleep(2 * time.Millisecond)
		return run.ID
	}
	tr.ok = create(2)
	r.report(t, r.a, tr.ok, proto.AppJobRunning, nil)
	r.report(t, r.a, tr.ok, proto.AppJobSucceeded, exit(0))
	tr.failed = create(2)
	r.report(t, r.a, tr.failed, proto.AppJobRunning, nil)
	r.report(t, r.a, tr.failed, proto.AppJobFailed, exit(tr.failExit))
	tr.canceled = create(2)
	r.report(t, r.a, tr.canceled, proto.AppJobRunning, nil)
	if _, err := r.svc.CancelJobRun(t.Context(), tr.canceled); err != nil {
		t.Fatal(err)
	}
	r.report(t, r.a, tr.canceled, proto.AppJobCanceled, exit(143))
	tr.pending = create(0)
	tr.running = create(1)
	r.report(t, r.a, tr.running, proto.AppJobRunning, nil)
	tr.canceling = create(2)
	r.report(t, r.a, tr.canceling, proto.AppJobRunning, nil)
	if got, err := r.svc.CancelJobRun(t.Context(), tr.canceling); err != nil || got.State != proto.AppJobCanceling {
		t.Fatalf("cancel = %+v %v", got, err)
	}
	return tr
}

var admin = tasks.Caller{UserID: 1, Admin: true}

func (tr *taskRuns) list(t *testing.T, q tasks.Query) []tasks.Row {
	t.Helper()
	if q.Since.IsZero() {
		q.Since = tr.started.Add(-7 * 24 * time.Hour)
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	q.Caller = admin
	rows, err := tr.svc.JobRunTasks().List(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func rowIDs(rows []tasks.Row) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Task.ID)
	}
	return out
}

// The provider words every state of a run: phase, outcome, label in both
// languages, who the parent is, what can be done now.
func TestJobRunTasksWordEachState(t *testing.T) {
	tr := newTaskRuns(t)
	p := tr.svc.JobRunTasks()
	if p.Kind() != "app_job_run" || p.Category() != dto.TaskCategorySubmitted || p.Label().EN != "Job run" || p.Label().ZH != "任务执行" {
		t.Fatalf("provider = %s %s %+v", p.Kind(), p.Category(), p.Label())
	}
	rows := tr.list(t, tasks.Query{})
	// Newest first: the runs in progress, then the ended ones, by creation.
	want := []string{tr.canceling, tr.running, tr.pending, tr.canceled, tr.failed, tr.ok}
	if got := rowIDs(rows); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	byID := map[string]dto.Task{}
	for _, row := range rows {
		byID[row.Task.ID] = row.Task
		if row.Task.Kind != "app_job_run" || row.Task.KindLabel.EN != "Job run" || row.Task.Title != "burn / burn" ||
			row.Task.Link != "/tasks/job-runs/"+row.Task.ID {
			t.Errorf("%s = %+v", row.Task.ID, row.Task)
		}
		if row.Task.Parent == nil || row.Task.Parent.Kind != "app_instance" || row.Task.Parent.ID != tr.inst.ID || row.Task.Parent.Name != tr.inst.Name {
			t.Errorf("%s parent = %+v, want the instance %s named %q", row.Task.ID, row.Task.Parent, tr.inst.ID, tr.inst.Name)
		}
		if row.NodeID != tr.a.ID {
			t.Errorf("%s node = %d, want %d", row.Task.ID, row.NodeID, tr.a.ID)
		}
		if !row.At.Equal(row.Task.CreatedAt) {
			t.Errorf("%s ordered at %v, created %v", row.Task.ID, row.At, row.Task.CreatedAt)
		}
	}
	for _, c := range []struct {
		id                   string
		phase, state         string
		en, zh               string
		outcome              string
		actions              []string
		ended, started, fail bool
	}{
		{tr.pending, dto.TaskPhasePending, proto.AppJobPending, "Pending", "等待中", "", []string{"open", "cancel"}, false, false, false},
		{tr.running, dto.TaskPhaseRunning, proto.AppJobRunning, "Running", "运行中", "", []string{"open", "cancel"}, false, true, false},
		{tr.canceling, dto.TaskPhaseStopping, proto.AppJobCanceling, "Stopping", "停止中", "", []string{"open"}, false, true, false},
		{tr.ok, dto.TaskPhaseEnded, proto.AppJobSucceeded, "Succeeded", "成功", dto.TaskOutcomeSucceeded, []string{"open", "retry", "delete"}, true, true, false},
		{tr.failed, dto.TaskPhaseEnded, proto.AppJobFailed, "Failed", "失败", dto.TaskOutcomeFailed, []string{"open", "retry", "delete"}, true, true, true},
		{tr.canceled, dto.TaskPhaseEnded, proto.AppJobCanceled, "Canceled", "已取消", dto.TaskOutcomeCanceled, []string{"open", "retry", "delete"}, true, true, false},
	} {
		task := byID[c.id]
		if task.Phase != c.phase || task.StateRaw != c.state || task.StateLabel.EN != c.en || task.StateLabel.ZH != c.zh {
			t.Errorf("%s: phase %q state %q label %+v, want %q %q %q/%q", c.state, task.Phase, task.StateRaw, task.StateLabel, c.phase, c.state, c.en, c.zh)
		}
		if c.outcome == "" && task.Outcome != nil || c.outcome != "" && (task.Outcome == nil || *task.Outcome != c.outcome) {
			t.Errorf("%s: outcome = %v, want %q", c.state, task.Outcome, c.outcome)
		}
		if !reflect.DeepEqual(task.Actions, c.actions) {
			t.Errorf("%s: actions = %v, want %v", c.state, task.Actions, c.actions)
		}
		if (task.EndedAt != nil) != c.ended || (task.StartedAt != nil) != c.started {
			t.Errorf("%s: started %v ended %v", c.state, task.StartedAt, task.EndedAt)
		}
		if (task.Failure != nil) != c.fail {
			t.Errorf("%s: failure = %+v", c.state, task.Failure)
		}
		if task.EndedAt != nil && task.EndedAt.Location() != time.UTC {
			t.Errorf("%s: ended in %v, want UTC", c.state, task.EndedAt.Location())
		}
	}
	f := byID[tr.failed].Failure
	if f.Code != proto.ErrorAppJobExited || f.Params["exit_code"] != "3" || f.Message == "" {
		t.Errorf("failure = %+v", f)
	}
}

// The cards a run holds are named by node and index, a run over two nodes
// with each rank's.
func TestJobRunTasksNameTheirCardsRankByRank(t *testing.T) {
	tr := newTaskRuns(t)
	rows := tr.list(t, tasks.Query{})
	byID := map[string]tasks.Row{}
	for _, row := range rows {
		byID[row.Task.ID] = row
	}
	if got, want := byID[tr.pending].Cards, []tasks.Card{{NodeID: tr.a.ID, GPUIndex: 0}}; !reflect.DeepEqual(got, want) {
		t.Errorf("pending run cards = %v, want %v", got, want)
	}
	// An ended run is still named by the cards it held.
	if got, want := byID[tr.ok].Cards, []tasks.Card{{NodeID: tr.a.ID, GPUIndex: 2}}; !reflect.DeepEqual(got, want) {
		t.Errorf("ended run cards = %v, want %v", got, want)
	}
}

// A run over two nodes names the cards of each rank.
func TestJobRunTasksNameTheCardsOfARunOverTwoNodes(t *testing.T) {
	cr, inst := collectiveRig(t)
	run, err := cr.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(cr, []int{1, 0}, []int{1, 0}), 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := cr.svc.JobRunTasks().List(t.Context(), tasks.Query{Caller: admin, Since: time.Now().Add(-time.Hour), Limit: 10})
	if err != nil || len(got) != 1 || got[0].Task.ID != run.ID {
		t.Fatalf("rows = %+v %v", got, err)
	}
	if want := []tasks.Card{{NodeID: cr.a.ID, GPUIndex: 0}, {NodeID: cr.a.ID, GPUIndex: 1}, {NodeID: cr.b.ID, GPUIndex: 0}, {NodeID: cr.b.ID, GPUIndex: 1}}; !reflect.DeepEqual(got[0].Cards, want) {
		t.Errorf("cards = %v, want %v", got[0].Cards, want)
	}
	if got[0].NodeID != cr.a.ID {
		t.Errorf("node = %d, want rank 0's %d", got[0].NodeID, cr.a.ID)
	}
}

// A job run's task row carries its run group, who started it and the
// verdict and headline of its result file; a list for a group keeps that
// group's runs only, and a name that is no group is refused by the kind.
func TestJobRunTasksCarryGroupCreatorAndResult(t *testing.T) {
	r, inst, _ := burnRig(t)
	req := runRequest(nil, r.a.UUID, 0)
	req.Group = "suite-1"
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 7)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 7); err != nil {
		t.Fatal(err)
	}
	file := `{"schema":1,"verdict":"warn","headline":{"label":{"en":"Max temperature","zh":"最高温度"},"value":84,"unit":"C"}}`
	st := proto.AppJobRunStatus{ID: run.ID, State: proto.AppJobSucceeded, ExitCode: exit(0), ResultFile: []byte(file)}
	if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: r.a.ID, Status: st}}); err != nil {
		t.Fatal(err)
	}
	p := r.svc.JobRunTasks()
	q := tasks.Query{Caller: tasks.Caller{Admin: true}, Group: "suite-1", Since: time.Now().Add(-time.Hour), Limit: 10}
	rows, err := p.List(t.Context(), q)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %+v %v", rows, err)
	}
	got := rows[0]
	if got.Task.ID != run.ID || got.Task.Group != "suite-1" || got.UserID != 7 || got.Task.Result == nil || got.Task.Result.Verdict != "warn" ||
		got.Task.Result.Headline == nil || got.Task.Result.Headline.Value != 84 || got.Task.Result.Headline.Label.ZH != "最高温度" {
		t.Fatalf("row = %+v (result %+v)", got, got.Task.Result)
	}
	if g, ok := p.(tasks.GroupedProvider); !ok || !g.ValidGroup("suite-1") || g.ValidGroup("Suite 1") {
		t.Fatal("job runs are a grouped kind that checks group names")
	}
}

// A running run's task row carries the steps its job's progress file last
// reported; a run that ended, or whose file gives no total, carries none.
func TestJobRunTasksCarryTheProgressOfARunningRun(t *testing.T) {
	r, inst, _ := burnRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 0), 7)
	if err != nil {
		t.Fatal(err)
	}
	other, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 7)
	if err != nil {
		t.Fatal(err)
	}
	reports := []approw.JobRunReport{
		{NodeID: r.a.ID, Status: proto.AppJobRunStatus{ID: run.ID, State: proto.AppJobRunning, ProgressFile: []byte(`{"schema":1,"step":30,"total":120}`)}},
		{NodeID: r.a.ID, Status: proto.AppJobRunStatus{ID: other.ID, State: proto.AppJobRunning, ProgressFile: []byte(`{"schema":1,"step":30}`)}},
	}
	if err := r.st.ApplyAppJobRunStatuses(reports); err != nil {
		t.Fatal(err)
	}
	rows, err := r.svc.JobRunTasks().List(t.Context(), tasks.Query{Caller: tasks.Caller{Admin: true}, Since: time.Now().Add(-time.Hour), Limit: 10})
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %+v %v", rows, err)
	}
	for _, row := range rows {
		switch row.Task.ID {
		case run.ID:
			if p := row.Task.Progress; p == nil || p.Done != 30 || p.Total != 120 || p.Unit != "steps" {
				t.Fatalf("progress = %+v", p)
			}
		case other.ID:
			if row.Task.Progress != nil {
				t.Fatalf("progress without a total = %+v", row.Task.Progress)
			}
		}
	}
	r.report(t, r.a, run.ID, proto.AppJobSucceeded, exit(0))
	rows, _ = r.svc.JobRunTasks().List(t.Context(), tasks.Query{Caller: tasks.Caller{Admin: true}, Since: time.Now().Add(-time.Hour), Limit: 10})
	for _, row := range rows {
		if row.Task.ID == run.ID && row.Task.Progress != nil {
			t.Fatalf("an ended run's progress = %+v", row.Task.Progress)
		}
	}
}
