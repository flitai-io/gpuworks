package store

import (
	"fmt"
	"reflect"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// The task center's window reads (ADR 0149) over each owner's table. Rows
// are written the way their writers write them: every time in UTC (GORM's
// NowFunc and the stores' explicit times), since SQLite compares a time as
// text in the zone it was stored in.

// tcRow is one row a test seeds: the owner-neutral part of what an owner's
// table keeps.
type tcRow struct {
	n     int
	state string
	at    time.Time
	node  uint
	user  uint
}

// tcOwner is one owner's table as the window reads see it.
type tcOwner struct {
	name          string
	active, ended []string
	id            func(n int) string
	insert        func(t *testing.T, st *Store, r tcRow)
	read          func(st *Store, w taskrow.Window) ([]string, error)
}

const tcOtherState = "zz_other"

func tcNumeric(n int) string { return strconv.Itoa(n) }

func tcCreate(t *testing.T, st *Store, row any) {
	t.Helper()
	if err := st.DB().Create(row).Error; err != nil {
		t.Fatalf("seed %T: %v", row, err)
	}
}

func tcIDs[T any](rows []T, err error, id func(T) string) ([]string, error) {
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, id(r))
	}
	return out, nil
}

func tcOwners() []tcOwner {
	return []tcOwner{
		{
			name: "app job runs", active: appJobActiveStates,
			ended: []string{proto.AppJobSucceeded, proto.AppJobFailed, proto.AppJobCanceled},
			id:    func(n int) string { return fmt.Sprintf("jobrun-%012d", n) },
			insert: func(t *testing.T, st *Store, r tcRow) {
				id := fmt.Sprintf("jobrun-%012d", r.n)
				tcCreate(t, st, &AppJobRun{ID: id, InstanceID: "app-000000000001", App: "burn", Job: "burn", State: r.state, NodeID: r.node, CreatedAt: r.at, UpdatedAt: r.at})
				tcCreate(t, st, &AppJobRunRank{RunID: id, NodeRank: 0, NodeID: r.node, State: r.state, UpdatedAt: r.at})
			},
			read: func(st *Store, w taskrow.Window) ([]string, error) {
				rows, err := st.AppJobRunTasks(w)
				return tcIDs(rows, err, func(r approw.JobRun) string { return r.ID })
			},
		},
		{
			name: "batches", active: []string{"validating", "in_progress", "finalizing", "cancelling"},
			ended: []string{"completed", "failed", "expired", "cancelled"},
			id:    func(n int) string { return fmt.Sprintf("batch_%012d", n) },
			insert: func(t *testing.T, st *Store, r tcRow) {
				tcCreate(t, st, &Batch{TenantID: DefaultTenantID, ID: fmt.Sprintf("batch_%012d", r.n), UserID: r.user, Endpoint: "/v1/chat/completions", InputFileID: "file-in",
					CompletionWindow: "24h", Status: r.state, CreatedAt: r.at, ExpiresAt: r.at.Add(24 * time.Hour)})
			},
			read: func(st *Store, w taskrow.Window) ([]string, error) {
				rows, err := st.BatchTasksAcrossTenants(w)
				return tcIDs(rows, err, func(r Batch) string { return r.ID })
			},
		},
		{
			name: "benchmark runs", active: []string{"pending", "running"}, ended: []string{"done", "failed", "canceled"},
			id: tcNumeric,
			insert: func(t *testing.T, st *Store, r tcRow) {
				tcCreate(t, st, &BenchmarkRun{TenantID: DefaultTenantID, ID: uint(r.n), Name: fmt.Sprintf("run %d", r.n), State: r.state, CreatedAt: r.at, UpdatedAt: r.at})
			},
			read: func(st *Store, w taskrow.Window) ([]string, error) {
				rows, err := st.BenchmarkTasksAcrossTenants(w, "")
				return tcIDs(rows, err, func(r taskrow.Benchmark) string { return tcNumeric(int(r.ID)) })
			},
		},
		{
			name: "model files", active: ModelFileOpActive, ended: ModelFileOpEnded, id: tcNumeric,
			insert: func(t *testing.T, st *Store, r tcRow) {
				tcCreate(t, st, &ModelFile{ID: uint(r.n), ModelID: uint(r.n), StorageID: 1, NodeID: r.node, Path: fmt.Sprintf("m/%d", r.n), State: r.state, CreatedAt: r.at, UpdatedAt: r.at})
			},
			read: func(st *Store, w taskrow.Window) ([]string, error) {
				rows, err := st.ModelFileTasks(w)
				return tcIDs(rows, err, func(r taskrow.ModelFileOp) string { return tcNumeric(int(r.ID)) })
			},
		},
		{
			name: "image transfers", active: ImageTransferActive, ended: ImageTransferEnded, id: tcNumeric,
			insert: func(t *testing.T, st *Store, r tcRow) {
				tcCreate(t, st, &ImageNode{ID: uint(r.n), ImageVersionID: uint(r.n), NodeID: r.node, State: r.state, CreatedAt: r.at, UpdatedAt: r.at})
			},
			read: func(st *Store, w taskrow.Window) ([]string, error) {
				rows, err := st.ImageTransferTasks(w)
				return tcIDs(rows, err, func(r taskrow.ImageTransfer) string { return tcNumeric(int(r.ID)) })
			},
		},
		{
			name: "network tests", active: []string{NetworkTestRunning}, ended: []string{NetworkTestDone, NetworkTestInterrupted},
			id: tcNumeric,
			insert: func(t *testing.T, st *Store, r tcRow) {
				tcCreate(t, st, &NetworkTestRun{ID: uint(r.n), Status: r.state, Kind: "tcp", StartedAt: r.at})
			},
			read: func(st *Store, w taskrow.Window) ([]string, error) {
				rows, err := st.NetworkTestTasks(w)
				return tcIDs(rows, err, func(r taskrow.NetworkTest) string { return tcNumeric(int(r.ID)) })
			},
		},
	}
}

// tcBase is the instant the tests count from, a whole second so a stored
// time reads back equal.
func tcBase() time.Time { return time.Now().UTC().Truncate(time.Second) }

func tcWant(o tcOwner, ns ...int) []string {
	out := make([]string, 0, len(ns))
	for _, n := range ns {
		out = append(out, o.id(n))
	}
	return out
}

func tcRead(t *testing.T, o tcOwner, st *Store, w taskrow.Window) []string {
	t.Helper()
	got, err := o.read(st, w)
	if err != nil {
		t.Fatalf("%s: %v", o.name, err)
	}
	return got
}

func tcCheck(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// The window reads the rows in progress at any age and the ended ones from
// Since on: a row that is neither, one that ended before Since, and a row
// of a state that is not a task are left out; the halves are newest first,
// the rows in progress before the ended ones.
func TestTaskWindowReadsActiveAtAnyAgeAndEndedFromSince(t *testing.T) {
	for _, o := range tcOwners() {
		t.Run(o.name, func(t *testing.T) {
			st := newTestStore(t)
			t.Cleanup(func() { _ = st.Close() })
			base := tcBase()
			since := base.Add(-7 * 24 * time.Hour)
			for _, r := range []tcRow{
				{n: 1, state: o.active[0], at: base.Add(-time.Hour)},
				{n: 2, state: o.active[len(o.active)-1], at: base.Add(-30 * 24 * time.Hour)},
				{n: 3, state: o.ended[0], at: base.Add(-2 * time.Hour)},
				{n: 4, state: o.ended[len(o.ended)-1], at: base.Add(-3 * time.Hour)},
				{n: 5, state: o.ended[0], at: since.Add(-time.Second)},
				{n: 6, state: o.ended[0], at: base.Add(-10 * 24 * time.Hour)},
				{n: 7, state: o.ended[0], at: since},
				{n: 8, state: tcOtherState, at: base.Add(-time.Hour)},
				{n: 9, state: tcOtherState, at: base.Add(-30 * 24 * time.Hour)},
			} {
				o.insert(t, st, r)
			}
			w := taskrow.Window{ActiveStates: o.active, EndedStates: o.ended, Since: since}
			tcCheck(t, "both halves", tcRead(t, o, st, w), tcWant(o, 1, 2, 3, 4, 7))

			w.EndedStates = nil
			tcCheck(t, "rows in progress only", tcRead(t, o, st, w), tcWant(o, 1, 2))
			w.EndedStates, w.ActiveStates = o.ended, nil
			tcCheck(t, "ended rows only", tcRead(t, o, st, w), tcWant(o, 3, 4, 7))
			w.EndedStates = o.ended[len(o.ended)-1:]
			if len(o.ended) > 1 {
				tcCheck(t, "one ended state", tcRead(t, o, st, w), tcWant(o, 4))
			}
			w.EndedStates, w.ActiveStates = nil, nil
			tcCheck(t, "no states", tcRead(t, o, st, w), nil)

			// A later Since drops the ended rows it passes, never a row in
			// progress.
			w = taskrow.Window{ActiveStates: o.active, EndedStates: o.ended, Since: base.Add(-150 * time.Minute)}
			tcCheck(t, "since 2.5h ago", tcRead(t, o, st, w), tcWant(o, 1, 2, 3))
			w.Since = base
			tcCheck(t, "since now", tcRead(t, o, st, w), tcWant(o, 1, 2))
		})
	}
}

// Each half is cut at the window's limit on its own, a limit of zero or one
// beyond the cap reads the cap, and the newest rows are the ones kept.
func TestTaskWindowLimitBoundsEachHalf(t *testing.T) {
	for _, o := range tcOwners() {
		t.Run(o.name, func(t *testing.T) {
			st := newTestStore(t)
			base := tcBase()
			active, ended := 130, 130
			for i := 1; i <= active; i++ {
				o.insert(t, st, tcRow{n: i, state: o.active[0], at: base.Add(-time.Duration(i) * time.Minute)})
			}
			for i := 1; i <= ended; i++ {
				o.insert(t, st, tcRow{n: 1000 + i, state: o.ended[0], at: base.Add(-time.Duration(i) * time.Minute)})
			}
			w := taskrow.Window{ActiveStates: o.active, EndedStates: o.ended, Since: base.Add(-24 * time.Hour)}
			for limit, want := range map[int]int{0: 202, -3: 202, 500: 202, 101: 202, 100: 200, 2: 4, 1: 2} {
				w.Limit = limit
				if got := tcRead(t, o, st, w); len(got) != want {
					t.Errorf("limit %d read %d rows, want %d", limit, len(got), want)
				}
			}
			w.Limit = 2
			tcCheck(t, "the newest of each half", tcRead(t, o, st, w), tcWant(o, 1, 2, 1001, 1002))
		})
	}
}

// The cursor cuts each half after the row it names, in the owner's order:
// newest first, then ID descending, and IDs of the numeric owners as numbers
// (9, 10, 11 order as numbers, not as text). Rows of equal time tie-break on
// the ID.
func TestTaskWindowCursorModes(t *testing.T) {
	for _, o := range tcOwners() {
		for _, half := range []string{"active", "ended"} {
			t.Run(o.name+"/"+half, func(t *testing.T) {
				st := newTestStore(t)
				base := tcBase()
				state, w := o.ended[0], taskrow.Window{EndedStates: o.ended, Since: base.Add(-24 * time.Hour)}
				if half == "active" {
					state, w = o.active[0], taskrow.Window{ActiveStates: o.active}
				}
				t0, t1, t2 := base.Add(-time.Hour), base.Add(-2*time.Hour), base.Add(-3*time.Hour)
				for _, r := range []tcRow{{n: 5, at: t0}, {n: 9, at: t1}, {n: 10, at: t1}, {n: 11, at: t1}, {n: 3, at: t2}} {
					r.state = state
					o.insert(t, st, r)
				}
				cut := func(mode taskrow.BoundMode, at time.Time, id int) []string {
					c := w
					c.Mode, c.At, c.ID = mode, at, o.id(id)
					return tcRead(t, o, st, c)
				}
				tcCheck(t, "no cursor", tcRead(t, o, st, w), tcWant(o, 5, 11, 10, 9, 3))
				tcCheck(t, "before t1", cut(taskrow.BoundBefore, t1, 0), tcWant(o, 3))
				tcCheck(t, "at or before t1", cut(taskrow.BoundAtOrBefore, t1, 0), tcWant(o, 11, 10, 9, 3))
				tcCheck(t, "before t0", cut(taskrow.BoundBefore, t0, 0), tcWant(o, 11, 10, 9, 3))
				tcCheck(t, "at or before t0", cut(taskrow.BoundAtOrBefore, t0, 0), tcWant(o, 5, 11, 10, 9, 3))
				tcCheck(t, "tuple t1 after 10", cut(taskrow.BoundTuple, t1, 10), tcWant(o, 9, 3))
				tcCheck(t, "tuple t1 after 9", cut(taskrow.BoundTuple, t1, 9), tcWant(o, 3))
				tcCheck(t, "tuple t1 after 11", cut(taskrow.BoundTuple, t1, 11), tcWant(o, 10, 9, 3))
				tcCheck(t, "tuple t0 after 5", cut(taskrow.BoundTuple, t0, 5), tcWant(o, 11, 10, 9, 3))
				tcCheck(t, "tuple t2 after 3", cut(taskrow.BoundTuple, t2, 3), nil)
				// A tuple walk visits every row once, whatever the page size.
				var seen []string
				c := w
				c.Limit = 2
				for {
					page := tcRead(t, o, st, c)
					if len(page) == 0 {
						break
					}
					seen = append(seen, page...)
					last := page[len(page)-1]
					row := map[string]time.Time{o.id(5): t0, o.id(9): t1, o.id(10): t1, o.id(11): t1, o.id(3): t2}[last]
					c.Mode, c.At, c.ID = taskrow.BoundTuple, row, last
				}
				tcCheck(t, "paged walk", seen, tcWant(o, 5, 11, 10, 9, 3))
			})
		}
	}
}
