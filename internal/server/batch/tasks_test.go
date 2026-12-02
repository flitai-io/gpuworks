package batch

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/tasks"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// taskRepo is the in-memory repository with the task center's read, applying
// a window as the store does: the rows in progress at any age and the ended
// ones created from Since on, each half newest first (then ID descending),
// cut by the cursor, a user's own when the window names one, the IDs that
// contain the text, none for a node, and at most the limit of each half.
type taskRepo struct {
	*memRepo
	windows []taskrow.Window
	err     error
}

func (m *taskRepo) TaskBatches(w taskrow.Window) ([]Batch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.windows = append(m.windows, w)
	if m.err != nil {
		return nil, m.err
	}
	if w.NodeID != 0 {
		return nil, nil
	}
	half := func(states []string, since *time.Time) []Batch {
		var out []Batch
		for _, b := range m.batches {
			switch {
			case !slices.Contains(states, b.Status):
			case since != nil && b.CreatedAt.Before(*since):
			case w.UserID != 0 && b.UserID != w.UserID:
			case w.Text != "" && !strings.Contains(b.ID, w.Text):
			case !afterCursor(w, b):
			default:
				out = append(out, b)
			}
		}
		slices.SortFunc(out, func(a, b Batch) int {
			if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
				return c
			}
			return strings.Compare(b.ID, a.ID)
		})
		if w.Limit > 0 && len(out) > w.Limit {
			out = out[:w.Limit]
		}
		return out
	}
	since := w.Since
	return append(half(w.ActiveStates, nil), half(w.EndedStates, &since)...), nil
}

func afterCursor(w taskrow.Window, b Batch) bool {
	switch w.Mode {
	case taskrow.BoundBefore:
		return b.CreatedAt.Before(w.At)
	case taskrow.BoundAtOrBefore:
		return !b.CreatedAt.After(w.At)
	case taskrow.BoundTuple:
		return b.CreatedAt.Before(w.At) || b.CreatedAt.Equal(w.At) && b.ID < w.ID
	}
	return true
}

type taskRig struct {
	svc  *Service
	repo *taskRepo
	base time.Time
}

func newTaskRig(t *testing.T) *taskRig {
	t.Helper()
	repo := &taskRepo{memRepo: newMemRepo()}
	base := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	return &taskRig{svc: New(repo, nil, Config{Dir: t.TempDir(), Clock: newFakeClock()}), repo: repo, base: base}
}

func (r *taskRig) add(b Batch) {
	if b.Endpoint == "" {
		b.Endpoint = EndpointChat
	}
	b.ExpiresAt = b.CreatedAt.Add(24 * time.Hour)
	_ = r.repo.CreateBatch(b)
}

func (r *taskRig) list(t *testing.T, q tasks.Query) []tasks.Row {
	t.Helper()
	if q.Since.IsZero() {
		q.Since = r.base.Add(-7 * 24 * time.Hour)
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	rows, err := r.svc.Tasks().List(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func ids(rows []tasks.Row) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Task.ID)
	}
	return out
}

func at(p time.Time) *time.Time { return &p }

// A batch is worded by its status: phase, outcome and labels in both
// languages, progress in requests, a failed batch's code, when it started
// and ended, the actions an administrator and a user have.
func TestBatchTasksWordEachStatus(t *testing.T) {
	r := newTaskRig(t)
	b := r.base
	r.add(Batch{ID: "b-validating", UserID: 5, Status: StatusValidating, Model: "qwen", CreatedAt: b.Add(-1 * time.Minute), Total: 0})
	r.add(Batch{ID: "b-progress", UserID: 5, Status: StatusInProgress, Model: "qwen", CreatedAt: b.Add(-2 * time.Minute), Total: 10, Completed: 3, Failed: 1, InProgressAt: at(b.Add(-90 * time.Second))})
	r.add(Batch{ID: "b-finalizing", UserID: 5, Status: StatusFinalizing, CreatedAt: b.Add(-3 * time.Minute), Total: 4, Completed: 4})
	r.add(Batch{ID: "b-cancelling", UserID: 5, Status: StatusCancelling, CreatedAt: b.Add(-4 * time.Minute), CancellingAt: at(b)})
	r.add(Batch{ID: "b-completed", UserID: 5, Status: StatusCompleted, CreatedAt: b.Add(-5 * time.Minute), Total: 2, Completed: 2, CompletedAt: at(b.Add(-time.Minute))})
	r.add(Batch{ID: "b-failed", UserID: 5, Status: StatusFailed, CreatedAt: b.Add(-6 * time.Minute), ErrorCode: "BATCH_INPUT_INVALID", ErrorMessage: "line 3 is not JSON", FailedAt: at(b.Add(-2 * time.Minute))})
	r.add(Batch{ID: "b-expired", UserID: 5, Status: StatusExpired, CreatedAt: b.Add(-7 * time.Minute), ExpiredAt: at(b.Add(-3 * time.Minute)), Total: 5, Failed: 5})
	r.add(Batch{ID: "b-cancelled", UserID: 5, Status: StatusCancelled, CreatedAt: b.Add(-8 * time.Minute), CancelledAt: at(b.Add(-4 * time.Minute))})

	p := r.svc.Tasks()
	if p.Kind() != "batch" || p.Category() != dto.TaskCategorySubmitted || p.Label().EN != "Batch" || p.Label().ZH != "批处理任务" ||
		!p.Visible(tasks.Caller{UserID: 5}) || !p.Visible(tasks.Caller{Admin: true}) {
		t.Fatalf("provider = %s %s %+v", p.Kind(), p.Category(), p.Label())
	}
	rows := r.list(t, tasks.Query{Caller: tasks.Caller{UserID: 1, Admin: true}})
	want := []string{"b-validating", "b-progress", "b-finalizing", "b-cancelling", "b-completed", "b-failed", "b-expired", "b-cancelled"}
	if got := ids(rows); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	by := map[string]tasks.Row{}
	for _, row := range rows {
		by[row.Task.ID] = row
	}
	for _, c := range []struct {
		id, phase, en, zh, outcome string
		actions                    []string
	}{
		{"b-validating", dto.TaskPhasePending, "Validating", "校验中", "", []string{"open", "cancel"}},
		{"b-progress", dto.TaskPhaseRunning, "In progress", "进行中", "", []string{"open", "cancel"}},
		{"b-finalizing", dto.TaskPhaseRunning, "Finalizing", "收尾中", "", []string{"open"}},
		{"b-cancelling", dto.TaskPhaseStopping, "Cancelling", "取消中", "", []string{"open"}},
		{"b-completed", dto.TaskPhaseEnded, "Completed", "已完成", dto.TaskOutcomeSucceeded, []string{"open"}},
		{"b-failed", dto.TaskPhaseEnded, "Failed", "失败", dto.TaskOutcomeFailed, []string{"open"}},
		{"b-expired", dto.TaskPhaseEnded, "Expired", "已过期", dto.TaskOutcomeFailed, []string{"open"}},
		{"b-cancelled", dto.TaskPhaseEnded, "Cancelled", "已取消", dto.TaskOutcomeCanceled, []string{"open"}},
	} {
		row := by[c.id]
		task := row.Task
		if task.Phase != c.phase || task.StateLabel.EN != c.en || task.StateLabel.ZH != c.zh || !reflect.DeepEqual(task.Actions, c.actions) {
			t.Errorf("%s = phase %q label %+v actions %v", c.id, task.Phase, task.StateLabel, task.Actions)
		}
		if c.outcome == "" && task.Outcome != nil || c.outcome != "" && (task.Outcome == nil || *task.Outcome != c.outcome) {
			t.Errorf("%s outcome = %v, want %q", c.id, task.Outcome, c.outcome)
		}
		if row.UserID != 5 || !row.At.Equal(task.CreatedAt) || task.Kind != "batch" || task.Link != "/batches?detail="+c.id {
			t.Errorf("%s row = %+v", c.id, row)
		}
	}
	// Cancel is offered to an administrator for a batch Cancellable allows
	// (validating, in progress) and no other.
	for id, canCancel := range map[string]bool{"b-validating": true, "b-progress": true, "b-finalizing": false, "b-cancelling": false, "b-completed": false} {
		if got := slices.Contains(by[id].Task.Actions, dto.TaskActionCancel); got != canCancel || Cancellable(by[id].Task.StateRaw) != canCancel {
			t.Errorf("%s offers cancel = %v, Cancellable(%q) = %v, want %v", id, got, by[id].Task.StateRaw, Cancellable(by[id].Task.StateRaw), canCancel)
		}
	}
	// Titles are model · endpoint, the ID when the batch names no model.
	if by["b-progress"].Task.Title != "qwen · /v1/chat/completions" || by["b-finalizing"].Task.Title != "b-finalizing · /v1/chat/completions" {
		t.Errorf("titles = %q, %q", by["b-progress"].Task.Title, by["b-finalizing"].Task.Title)
	}
	// Progress counts the requests that completed or failed.
	if pr := by["b-progress"].Task.Progress; pr == nil || pr.Done != 4 || pr.Total != 10 || pr.Unit != "requests" {
		t.Errorf("progress = %+v", pr)
	}
	if by["b-validating"].Task.Progress != nil {
		t.Errorf("a batch without a count has progress %+v", by["b-validating"].Task.Progress)
	}
	// Failure only for a failed batch, with its code and message.
	if f := by["b-failed"].Task.Failure; f == nil || f.Code != "BATCH_INPUT_INVALID" || f.Message != "line 3 is not JSON" || f.Params == nil {
		t.Errorf("failure = %+v", f)
	}
	for _, id := range []string{"b-expired", "b-cancelled", "b-completed", "b-progress"} {
		if by[id].Task.Failure != nil {
			t.Errorf("%s has a failure %+v", id, by[id].Task.Failure)
		}
	}
	// Start and end times: started when it went in progress, ended at the
	// time of the status that ended it (completed, failed, expired,
	// cancelled), in UTC.
	if s := by["b-progress"].Task.StartedAt; s == nil || !s.Equal(b.Add(-90*time.Second)) {
		t.Errorf("started = %v", s)
	}
	if by["b-validating"].Task.StartedAt != nil || by["b-progress"].Task.EndedAt != nil {
		t.Error("a batch that has not started or ended says it did")
	}
	for id, end := range map[string]time.Time{"b-completed": b.Add(-time.Minute), "b-failed": b.Add(-2 * time.Minute), "b-expired": b.Add(-3 * time.Minute), "b-cancelled": b.Add(-4 * time.Minute)} {
		if e := by[id].Task.EndedAt; e == nil || !e.Equal(end) || e.Location() != time.UTC {
			t.Errorf("%s ended = %v, want %v", id, e, end)
		}
	}
}

// endOf is the first end time a batch has, nil while it has none.
func TestEndOfABatch(t *testing.T) {
	now := time.Now()
	if endOf(Batch{}) != nil {
		t.Error("a batch without an end has one")
	}
	for name, b := range map[string]Batch{
		"completed": {CompletedAt: &now}, "failed": {FailedAt: &now}, "expired": {ExpiredAt: &now}, "cancelled": {CancelledAt: &now},
	} {
		if got := endOf(b); got == nil || !got.Equal(now) {
			t.Errorf("%s: endOf = %v", name, got)
		}
	}
	// A cancel that was requested but not yet done is no end.
	if endOf(Batch{CancellingAt: &now, FinalizingAt: &now, InProgressAt: &now}) != nil {
		t.Error("a batch still moving has an end")
	}
}

// A user sees their own batches only: the window carries their ID; an
// administrator's window carries none. A user is never offered cancel.
func TestBatchTasksOfAUserAreTheirOwn(t *testing.T) {
	r := newTaskRig(t)
	b := r.base
	r.add(Batch{ID: "mine-1", UserID: 7, Status: StatusInProgress, CreatedAt: b.Add(-time.Minute)})
	r.add(Batch{ID: "mine-2", UserID: 7, Status: StatusCompleted, CreatedAt: b.Add(-2 * time.Minute)})
	r.add(Batch{ID: "theirs", UserID: 8, Status: StatusInProgress, CreatedAt: b.Add(-3 * time.Minute)})
	r.add(Batch{ID: "none", UserID: 0, Status: StatusValidating, CreatedAt: b.Add(-4 * time.Minute)})

	rows := r.list(t, tasks.Query{Caller: tasks.Caller{UserID: 7}})
	if got, want := ids(rows), []string{"mine-1", "mine-2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("user 7 = %v, want %v", got, want)
	}
	if w := r.repo.windows[len(r.repo.windows)-1]; w.UserID != 7 {
		t.Errorf("the window's user = %d, want 7", w.UserID)
	}
	for _, row := range rows {
		if slices.Contains(row.Task.Actions, dto.TaskActionCancel) {
			t.Errorf("%s offers a user cancel: %v", row.Task.ID, row.Task.Actions)
		}
	}
	rows = r.list(t, tasks.Query{Caller: tasks.Caller{UserID: 1, Admin: true}})
	if got, want := ids(rows), []string{"mine-1", "mine-2", "theirs", "none"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("admin = %v, want %v", got, want)
	}
	if w := r.repo.windows[len(r.repo.windows)-1]; w.UserID != 0 {
		t.Errorf("an administrator's window names user %d", w.UserID)
	}
	if !slices.Contains(rows[0].Task.Actions, dto.TaskActionCancel) {
		t.Errorf("an administrator is not offered cancel of a batch in progress: %v", rows[0].Task.Actions)
	}
	if rows[0].UserID != 7 {
		t.Errorf("the row's user = %d", rows[0].UserID)
	}
}

// The query is the window (the provider merges the halves newest first):
// phases pick the halves, Since cuts the ended
// batches, Text the IDs, a node reads none, the cursor cuts, and limit+1
// rows are asked for and kept at most.
func TestBatchTasksFollowTheQuery(t *testing.T) {
	r := newTaskRig(t)
	b := r.base
	for i := 1; i <= 6; i++ {
		status := StatusInProgress
		if i%2 == 0 {
			status = StatusCompleted
		}
		r.add(Batch{ID: fmt.Sprintf("batch_%d", i), UserID: 7, Status: status, CreatedAt: b.Add(-time.Duration(i) * time.Hour)})
	}
	r.add(Batch{ID: "batch_old", UserID: 7, Status: StatusCompleted, CreatedAt: b.Add(-10 * 24 * time.Hour)})
	r.add(Batch{ID: "batch_old_running", UserID: 7, Status: StatusInProgress, CreatedAt: b.Add(-10 * 24 * time.Hour)})
	admin := tasks.Caller{Admin: true}
	got := func(q tasks.Query) []string { q.Caller = admin; return ids(r.list(t, q)) }

	if g, want := got(tasks.Query{}), []string{"batch_1", "batch_2", "batch_3", "batch_4", "batch_5", "batch_6", "batch_old_running"}; !reflect.DeepEqual(g, want) {
		t.Errorf("all = %v, want %v", g, want)
	}
	if g, want := got(tasks.Query{Phases: []string{dto.TaskPhaseEnded}}), []string{"batch_2", "batch_4", "batch_6"}; !reflect.DeepEqual(g, want) {
		t.Errorf("ended = %v, want %v", g, want)
	}
	if g, want := got(tasks.Query{Phases: []string{dto.TaskPhaseRunning}}), []string{"batch_1", "batch_3", "batch_5", "batch_old_running"}; !reflect.DeepEqual(g, want) {
		t.Errorf("running = %v, want %v", g, want)
	}
	if g := got(tasks.Query{Phases: []string{dto.TaskPhaseStopping}}); len(g) != 0 {
		t.Errorf("stopping = %v", g)
	}
	if g := got(tasks.Query{Since: b.Add(-150 * time.Minute)}); !reflect.DeepEqual(g, []string{"batch_1", "batch_2", "batch_3", "batch_5", "batch_old_running"}) {
		t.Errorf("since 2.5h ago = %v", g)
	}
	if g := got(tasks.Query{Text: "batch_old"}); !reflect.DeepEqual(g, []string{"batch_old_running"}) {
		t.Errorf("text = %v", g)
	}
	if g := got(tasks.Query{NodeID: 3}); len(g) != 0 {
		t.Errorf("a node's batches = %v", g)
	}
	// Limit n asks the store for n+1 of each half and keeps n+1 rows.
	rows := r.list(t, tasks.Query{Caller: admin, Limit: 2})
	if w := r.repo.windows[len(r.repo.windows)-1]; w.Limit != 3 {
		t.Errorf("the window's limit = %d, want 3", w.Limit)
	}
	if g := ids(rows); !reflect.DeepEqual(g, []string{"batch_1", "batch_2", "batch_3"}) {
		t.Errorf("limit 2 = %v", g)
	}
	// A cursor of this kind is a tuple on the row it names; of another kind
	// it is at-or-before or before by how the kinds sort.
	cursor := func(kind string) taskrow.BoundMode {
		r.list(t, tasks.Query{Caller: admin, Cursor: &tasks.Cursor{At: b.Add(-3 * time.Hour), Kind: kind, ID: "batch_3"}})
		return r.repo.windows[len(r.repo.windows)-1].Mode
	}
	if m := cursor("batch"); m != taskrow.BoundTuple {
		t.Errorf("same kind = %v", m)
	}
	if m := cursor("agent_upgrade"); m != taskrow.BoundAtOrBefore {
		t.Errorf("earlier kind = %v", m)
	}
	if m := cursor("model_file"); m != taskrow.BoundBefore {
		t.Errorf("later kind = %v", m)
	}
	rows = r.list(t, tasks.Query{Caller: admin, Cursor: &tasks.Cursor{At: b.Add(-3 * time.Hour), Kind: "batch", ID: "batch_3"}})
	if g := ids(rows); !reflect.DeepEqual(g, []string{"batch_4", "batch_5", "batch_6", "batch_old_running"}) {
		t.Errorf("after batch_3 = %v", g)
	}
}

// The window's states are the batch states split by phase.
func TestBatchTasksAskForEveryStatusOfTheirHalf(t *testing.T) {
	r := newTaskRig(t)
	r.list(t, tasks.Query{Caller: tasks.Caller{Admin: true}})
	w := r.repo.windows[len(r.repo.windows)-1]
	slices.Sort(w.ActiveStates)
	slices.Sort(w.EndedStates)
	if want := []string{StatusCancelling, StatusFinalizing, StatusInProgress, StatusValidating}; !reflect.DeepEqual(w.ActiveStates, want) {
		t.Errorf("active = %v, want %v", w.ActiveStates, want)
	}
	if want := []string{StatusCancelled, StatusCompleted, StatusExpired, StatusFailed}; !reflect.DeepEqual(w.EndedStates, want) {
		t.Errorf("ended = %v, want %v", w.EndedStates, want)
	}
	for _, s := range Statuses {
		if _, ok := batchStates[s]; !ok {
			t.Errorf("status %q has no word", s)
		}
	}
}

// A repository that cannot list tasks, or fails, fails the provider.
func TestBatchTasksFailWithTheirRepository(t *testing.T) {
	r := newTaskRig(t)
	r.repo.err = errors.New("database is locked")
	if _, err := r.svc.Tasks().List(context.Background(), tasks.Query{Caller: tasks.Caller{Admin: true}, Limit: 5}); err == nil || err.Error() != "database is locked" {
		t.Errorf("err = %v", err)
	}
	plain := New(newMemRepo(), nil, Config{Dir: t.TempDir(), Clock: newFakeClock()})
	if _, err := plain.Tasks().List(context.Background(), tasks.Query{Limit: 5}); !errors.Is(err, errNoTaskRepo) {
		t.Errorf("a repository without a task read: %v", err)
	}
}
