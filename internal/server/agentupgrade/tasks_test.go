package agentupgrade

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/tasks"
)

// upgradeRuns is a fixture with one run per state the task center words,
// each of one node, newest first:
//
//	running      its node is transferring
//	paused       the same with the run paused
//	stopping     the same with a stop requested
//	finished     its node succeeded
//	failedItems  finished, its node failed
//	interrupted  the run interrupted (target changed) with a queued node
//	old          finished eleven days ago
type upgradeRuns struct {
	*fixture
	ids  map[string]uint
	base time.Time
}

func newUpgradeRuns(t *testing.T) *upgradeRuns {
	t.Helper()
	f := newSlotsFixture(t, 7, true, 7)
	u := &upgradeRuns{fixture: f, ids: map[string]uint{}, base: f.now}
	// The interrupted run keeps a queued node, which blocks the creation of
	// another run, so it is created last.
	names := []string{"old", "failedItems", "finished", "stopping", "paused", "running", "interrupted"}
	newest := map[string]time.Duration{"running": 10, "paused": 20, "stopping": 30, "finished": 40, "failedItems": 50, "interrupted": 60}
	phases := map[string]string{"old": "succeeded", "interrupted": "queued", "failedItems": "failed", "finished": "succeeded",
		"stopping": "transferring", "paused": "transferring", "running": "transferring"}
	for i, name := range names {
		run := f.create(t, "key-"+name, []string{fmt.Sprintf("n%d", i+1)}, 0)
		id := run.Record.ID
		u.ids[name] = id
		age := newest[name] * time.Minute
		if name == "old" {
			age = 11 * 24 * time.Hour
		}
		if err := f.st.DB().Exec("UPDATE agent_upgrade_runs SET created_at = ? WHERE id = ?", u.base.Add(-age), id).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.st.DB().Model(&store.AgentUpgradeItem{}).Where("run_id = ?", id).Update("phase", phases[name]).Error; err != nil {
			t.Fatal(err)
		}
		switch name {
		case "paused":
			if err := f.st.PauseAgentUpgrade(id, "operator"); err != nil {
				t.Fatal(err)
			}
		case "stopping":
			if err := f.st.DB().Model(&store.AgentUpgradeRun{}).Where("id = ?", id).Update("stop_requested_at", u.base).Error; err != nil {
				t.Fatal(err)
			}
		case "interrupted":
			if err := f.st.InterruptAgentUpgrade(id, "target_changed"); err != nil {
				t.Fatal(err)
			}
		}
	}
	return u
}

func (u *upgradeRuns) list(t *testing.T, q tasks.Query) []tasks.Row {
	t.Helper()
	if q.Since.IsZero() {
		q.Since = u.base.Add(-7 * 24 * time.Hour)
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	if !q.Caller.Admin && q.Caller.UserID == 0 {
		q.Caller = tasks.Caller{UserID: 1, Admin: true}
	}
	rows, err := u.s.Tasks().List(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func (u *upgradeRuns) idsOf(names ...string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, strconv.FormatUint(uint64(u.ids[n]), 10))
	}
	return out
}

func taskIDs(rows []tasks.Row) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Task.ID)
	}
	return out
}

// An upgrade is worded by the state its items give it: phase, outcome
// (a finished run's follows its items), labels, progress in nodes, the
// interruption as its failure, and the actions.
func TestUpgradeTasksWordEachState(t *testing.T) {
	u := newUpgradeRuns(t)
	p := u.s.Tasks()
	if p.Kind() != "agent_upgrade" || p.Category() != dto.TaskCategorySystem || p.Label().EN != "Agent upgrade" || p.Label().ZH != "Agent 升级" {
		t.Fatalf("provider = %s %s %+v", p.Kind(), p.Category(), p.Label())
	}
	rows := u.list(t, tasks.Query{})
	want := u.idsOf("running", "paused", "stopping", "finished", "failedItems", "interrupted")
	if got := taskIDs(rows); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %v, want %v (the old finished run is outside the window)", got, want)
	}
	by := map[string]dto.Task{}
	for i, name := range []string{"running", "paused", "stopping", "finished", "failedItems", "interrupted"} {
		by[name] = rows[i].Task
		if rows[i].NodeID != 0 || rows[i].UserID != 0 || !rows[i].At.Equal(rows[i].Task.CreatedAt) {
			t.Errorf("%s row = %+v", name, rows[i])
		}
	}
	for _, c := range []struct {
		name, phase, state, en, zh, outcome string
		actions                             []string
		done, total                         int64
	}{
		{"running", dto.TaskPhaseRunning, "running", "Running", "升级中", "", []string{"open", "cancel"}, 0, 1},
		{"paused", dto.TaskPhaseRunning, "paused", "Paused", "已暂停", "", []string{"open", "cancel"}, 0, 1},
		{"stopping", dto.TaskPhaseStopping, "stopping", "Stopping", "停止中", "", []string{"open"}, 0, 1},
		{"finished", dto.TaskPhaseEnded, "finished", "Finished", "已完成", dto.TaskOutcomeSucceeded, []string{"open"}, 1, 1},
		{"failedItems", dto.TaskPhaseEnded, "finished", "Finished", "已完成", dto.TaskOutcomeFailed, []string{"open"}, 1, 1},
		{"interrupted", dto.TaskPhaseEnded, "interrupted", "Interrupted", "已中断", dto.TaskOutcomeFailed, []string{"open"}, 0, 1},
	} {
		task := by[c.name]
		if task.Phase != c.phase || task.StateRaw != c.state || task.StateLabel.EN != c.en || task.StateLabel.ZH != c.zh {
			t.Errorf("%s = phase %q state %q label %+v", c.name, task.Phase, task.StateRaw, task.StateLabel)
		}
		if task.Outcome == nil && c.outcome != "" || task.Outcome != nil && *task.Outcome != c.outcome {
			t.Errorf("%s outcome = %v, want %q", c.name, task.Outcome, c.outcome)
		}
		if !reflect.DeepEqual(task.Actions, c.actions) {
			t.Errorf("%s actions = %v, want %v", c.name, task.Actions, c.actions)
		}
		if pr := task.Progress; pr == nil || pr.Done != c.done || pr.Total != c.total || pr.Unit != "nodes" {
			t.Errorf("%s progress = %+v, want %d of %d nodes", c.name, pr, c.done, c.total)
		}
		id := strconv.FormatUint(uint64(u.ids[c.name]), 10)
		if task.Kind != "agent_upgrade" || task.ID != id || task.Title != "Agent target" || task.Link != "/nodes?agent_run="+id {
			t.Errorf("%s task = %+v", c.name, task)
		}
		if task.EndedAt != nil {
			t.Errorf("%s says it ended at %v: a run records no end", c.name, task.EndedAt)
		}
		if task.CreatedAt.Location() != time.UTC {
			t.Errorf("%s created in %v", c.name, task.CreatedAt.Location())
		}
	}
	if f := by["interrupted"].Failure; f == nil || f.Message != "target_changed" || f.Params == nil {
		t.Errorf("interrupted failure = %+v", f)
	}
	for _, name := range []string{"running", "paused", "stopping", "finished", "failedItems"} {
		if by[name].Failure != nil {
			t.Errorf("%s has a failure %+v", name, by[name].Failure)
		}
	}
	if !by["running"].CreatedAt.Equal(u.base.Add(-10 * time.Minute)) {
		t.Errorf("created = %v", by["running"].CreatedAt)
	}
}

// Only administrators see upgrades; a node filter finds none (upgrades are
// the fleet's); the old finished run shows when Since reaches it, and a run
// in progress shows whatever its age.
func TestUpgradeTasksVisibilityNodeAndSince(t *testing.T) {
	u := newUpgradeRuns(t)
	p := u.s.Tasks()
	if !p.Visible(tasks.Caller{UserID: 1, Admin: true}) || p.Visible(tasks.Caller{UserID: 2}) {
		t.Error("upgrades are visible to a user, or not to an administrator")
	}
	if rows := u.list(t, tasks.Query{NodeID: 4}); len(rows) != 0 {
		t.Errorf("a node's upgrades = %v", taskIDs(rows))
	}
	all := u.list(t, tasks.Query{Since: u.base.Add(-30 * 24 * time.Hour)})
	if got, want := taskIDs(all), u.idsOf("running", "paused", "stopping", "finished", "failedItems", "interrupted", "old"); !reflect.DeepEqual(got, want) {
		t.Errorf("since 30 days = %v, want %v", got, want)
	}
	if got, want := taskIDs(u.list(t, tasks.Query{Since: u.base.Add(time.Hour)})), u.idsOf("running", "paused", "stopping"); !reflect.DeepEqual(got, want) {
		t.Errorf("since the future = %v, want only the runs in progress %v", got, want)
	}
	// Cancel is offered for runs that have not ended and are not stopping,
	// whoever is asking (the caller is an administrator by Visible).
	if got := u.list(t, tasks.Query{Phases: []string{dto.TaskPhaseRunning}}); len(got) != 2 || !slices.Contains(got[0].Task.Actions, dto.TaskActionCancel) {
		t.Errorf("running = %v", taskIDs(got))
	}
}

// The phase filter, the text and the cursor cut the runs as the store's
// window does for its owners.
func TestUpgradeTasksPhasesTextAndCursor(t *testing.T) {
	u := newUpgradeRuns(t)
	ids := func(q tasks.Query) []string { return taskIDs(u.list(t, q)) }
	if got, want := ids(tasks.Query{Phases: []string{dto.TaskPhaseEnded}}), u.idsOf("finished", "failedItems", "interrupted"); !reflect.DeepEqual(got, want) {
		t.Errorf("ended = %v, want %v", got, want)
	}
	if got, want := ids(tasks.Query{Phases: []string{dto.TaskPhaseStopping}}), u.idsOf("stopping"); !reflect.DeepEqual(got, want) {
		t.Errorf("stopping = %v, want %v", got, want)
	}
	if got := ids(tasks.Query{Phases: []string{dto.TaskPhasePending}}); len(got) != 0 {
		t.Errorf("pending = %v", got)
	}
	if got := ids(tasks.Query{Text: "AGENT TAR"}); len(got) != 6 {
		t.Errorf("text, case-insensitive = %v", got)
	}
	if got := ids(tasks.Query{Text: "zzz"}); len(got) != 0 {
		t.Errorf("text zzz = %v", got)
	}
	// Limit n keeps n+1 rows.
	if got, want := ids(tasks.Query{Limit: 2}), u.idsOf("running", "paused", "stopping"); !reflect.DeepEqual(got, want) {
		t.Errorf("limit 2 = %v, want %v", got, want)
	}
	// A cursor of the kind cuts after the row it names, comparing the IDs of
	// rows created at the same time as numbers; an earlier kind keeps the
	// rows at the cursor's time too, a later one cuts them.
	paused := u.list(t, tasks.Query{})[1]
	for kind, want := range map[string][]string{
		"agent_upgrade": u.idsOf("stopping", "finished", "failedItems", "interrupted"),
		"a_kind_before": u.idsOf("paused", "stopping", "finished", "failedItems", "interrupted"),
		"app_job_run":   u.idsOf("stopping", "finished", "failedItems", "interrupted"),
		"model_file":    u.idsOf("stopping", "finished", "failedItems", "interrupted"),
	} {
		got := ids(tasks.Query{Cursor: &tasks.Cursor{At: paused.At, Kind: kind, ID: paused.Task.ID}})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("cursor of kind %s = %v, want %v", kind, got, want)
		}
	}
}

// Runs created at the same time order by ID as numbers: run 10 follows run
// 9 in a tuple cursor.
func TestUpgradeTasksTieBreakOnTheNumericID(t *testing.T) {
	f := newSlotsFixture(t, 3, true, 3)
	var ids []uint
	for i := 1; i <= 3; i++ {
		run := f.create(t, fmt.Sprintf("tie-%d", i), []string{fmt.Sprintf("n%d", i)}, 0)
		ids = append(ids, run.Record.ID)
		if err := f.st.DB().Model(&store.AgentUpgradeItem{}).Where("run_id = ?", run.Record.ID).Update("phase", "transferring").Error; err != nil {
			t.Fatal(err)
		}
	}
	// Give them the IDs 9, 10 and 11, all created at one instant.
	for i, id := range []uint{9, 10, 11} {
		for _, table := range []string{"agent_upgrade_items"} {
			if err := f.st.DB().Exec("UPDATE "+table+" SET run_id = ? WHERE run_id = ?", id, ids[i]).Error; err != nil {
				t.Fatal(err)
			}
		}
		if err := f.st.DB().Exec("UPDATE agent_upgrade_runs SET id = ?, created_at = ? WHERE id = ?", id, f.now, ids[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	q := tasks.Query{Caller: tasks.Caller{Admin: true}, Since: f.now.Add(-time.Hour), Limit: 10}
	rows, err := f.s.Tasks().List(context.Background(), q)
	if err != nil || !reflect.DeepEqual(taskIDs(rows), []string{"11", "10", "9"}) {
		t.Fatalf("rows = %v %v", taskIDs(rows), err)
	}
	q.Cursor = &tasks.Cursor{At: f.now, Kind: "agent_upgrade", ID: "10"}
	rows, err = f.s.Tasks().List(context.Background(), q)
	if err != nil || !reflect.DeepEqual(taskIDs(rows), []string{"9"}) {
		t.Errorf("after 10 = %v %v, want [9]", taskIDs(rows), err)
	}
}

// countPhases is countItems over the items' counts: the same figures for
// any mix of phases, an unknown phase counted in the total only.
func TestCountPhasesAgreesWithCountItems(t *testing.T) {
	phases := []string{"queued", "draining", "transferring", "waiting_registration", "observing_recovery", "succeeded", "failed",
		"skipped", "cancelled", "interrupted", "unconfirmed", "something_new"}
	mixes := [][]int{
		{},
		{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1},
		{5, 0, 0, 0, 0, 12, 0, 0, 0, 0, 0, 0},
		{0, 2, 3, 4, 5, 0, 6, 7, 8, 9, 10, 11},
		{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 4},
	}
	for i, mix := range mixes {
		var items []store.AgentUpgradeItem
		counts := map[string]int{}
		for j, n := range mix {
			for k := 0; k < n; k++ {
				items = append(items, store.AgentUpgradeItem{Phase: phases[j]})
			}
			if n > 0 {
				counts[phases[j]] = n
			}
		}
		got, want := countPhases(counts), countItems(items)
		if got != want {
			t.Errorf("mix %d: countPhases = %+v, countItems = %+v", i, got, want)
		}
		if got.Total != len(items) {
			t.Errorf("mix %d: total = %d, want %d", i, got.Total, len(items))
		}
		if want := got.Total - got.Queued - got.Active; got.Processed != want {
			t.Errorf("mix %d: processed = %d, want %d", i, got.Processed, want)
		}
	}
	// The active phases and the ones counted on their own.
	c := countPhases(map[string]int{"draining": 1, "transferring": 2, "waiting_registration": 3, "observing_recovery": 4, "queued": 5, "something_new": 6})
	if c.Active != 10 || c.Queued != 5 || c.Total != 21 || c.Processed != 6 {
		t.Errorf("counts = %+v", c)
	}
}

// runViewOf is runView's state from counts: interrupted before everything,
// stopping while something is active, paused while work remains.
func TestRunViewOfStates(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name   string
		run    store.AgentUpgradeRun
		counts Counts
		want   string
	}{
		{"nothing left", store.AgentUpgradeRun{}, Counts{Total: 2, Succeeded: 2}, "finished"},
		{"queued", store.AgentUpgradeRun{}, Counts{Total: 2, Queued: 2}, "running"},
		{"active", store.AgentUpgradeRun{}, Counts{Total: 2, Active: 1, Succeeded: 1}, "running"},
		{"paused with work", store.AgentUpgradeRun{PauseReason: "operator"}, Counts{Total: 2, Queued: 1, Succeeded: 1}, "paused"},
		{"paused with none", store.AgentUpgradeRun{PauseReason: "operator"}, Counts{Total: 2, Succeeded: 2}, "finished"},
		{"stop with active", store.AgentUpgradeRun{StopRequestedAt: &now}, Counts{Total: 2, Active: 1, Cancelled: 1}, "stopping"},
		{"stop done", store.AgentUpgradeRun{StopRequestedAt: &now}, Counts{Total: 2, Cancelled: 2}, "finished"},
		{"interrupted over paused", store.AgentUpgradeRun{InterruptedReason: "target_changed", PauseReason: "operator"}, Counts{Total: 1, Queued: 1}, "interrupted"},
	}
	for _, c := range cases {
		if got := runViewOf(c.run, c.counts); got.State != c.want || got.Counts != c.counts {
			t.Errorf("%s: state %q counts %+v, want %q", c.name, got.State, got.Counts, c.want)
		}
	}
}
