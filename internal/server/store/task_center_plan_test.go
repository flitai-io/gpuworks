package store

import (
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// tcStatement is one statement a store method ran, with its values.
type tcStatement struct {
	sql  string
	vars []any
}

// tcCapture records every query the store runs from now on, on the writer's
// handle and the reader's (they are one for an in-memory database).
func tcCapture(t *testing.T, st *Store) func() []tcStatement {
	t.Helper()
	var (
		mu  sync.Mutex
		got []tcStatement
	)
	record := func(tx *gorm.DB) {
		if tx.Statement == nil || tx.Statement.SQL.Len() == 0 {
			return
		}
		mu.Lock()
		got = append(got, tcStatement{sql: tx.Statement.SQL.String(), vars: append([]any(nil), tx.Statement.Vars...)})
		mu.Unlock()
	}
	seen := map[*gorm.DB]bool{}
	for _, db := range []*gorm.DB{st.db, st.readDB} {
		if db == nil || seen[db] {
			continue
		}
		seen[db] = true
		if err := db.Callback().Query().After("gorm:query").Register("task_center_test:capture", record); err != nil {
			t.Fatal(err)
		}
		// Scan into a struct runs as a row read.
		if err := db.Callback().Row().After("gorm:row").Register("task_center_test:capture_row", record); err != nil {
			t.Fatal(err)
		}
	}
	return func() []tcStatement {
		mu.Lock()
		defer mu.Unlock()
		return append([]tcStatement(nil), got...)
	}
}

var tcScan = regexp.MustCompile(`^SCAN (\S+)`)

// tcPlan is a statement's query plan, one line per step.
func tcPlan(t *testing.T, st *Store, s tcStatement) []string {
	t.Helper()
	var rows []struct{ Detail string }
	if err := st.DB().Raw("EXPLAIN QUERY PLAN "+s.sql, s.vars...).Scan(&rows).Error; err != nil {
		t.Fatalf("explain %s: %v", s.sql, err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Detail)
	}
	return out
}

// tcCheckPlan fails a plan that reads a table without an index, or sorts
// where it must not.
func tcCheckPlan(t *testing.T, s tcStatement, plan []string, mayTempSort bool, mayScan ...string) {
	t.Helper()
	for _, line := range plan {
		if m := tcScan.FindStringSubmatch(line); m != nil && !strings.Contains(line, "USING") && m[1] != "CONSTANT" && !slices.Contains(mayScan, m[1]) {
			t.Errorf("reads %s whole\n  sql: %s\n  plan: %s", m[1], s.sql, strings.Join(plan, " | "))
		}
		if strings.Contains(line, "TEMP B-TREE") && !mayTempSort {
			t.Errorf("sorts\n  sql: %s\n  plan: %s", s.sql, strings.Join(plan, " | "))
		}
	}
}

// tcActiveHalf says whether a task window statement is the rows-in-progress
// half: it tests the state column itself rather than the +state the ended
// half writes to keep the planner off the state index.
func tcActiveHalf(sql string, stateCol string) bool {
	return strings.Contains(sql, " "+stateCol+" IN ") || strings.Contains(sql, "`"+stateCol+"` IN ") || strings.Contains(sql, "("+stateCol+" IN ")
}

// tcExerciseWindows runs every window read with the filters and cursors the
// task center sends, so the statements they issue can be explained.
func tcExerciseWindows(t *testing.T, st *Store, base time.Time, deep bool) {
	t.Helper()
	since := base.Add(-7 * 24 * time.Hour)
	variants := func(o string, w taskrow.Window) []taskrow.Window {
		var out []taskrow.Window
		if !deep {
			out = append(out, w)
		}
		// Deep pages (a tuple cursor) and the job runs of a node are the
		// reads whose order the time index may not give.
		slow := func(c taskrow.Window) bool {
			return c.Mode == taskrow.BoundTuple || (c.NodeID != 0 && o == "app job runs")
		}
		for _, f := range []func(*taskrow.Window){
			func(c *taskrow.Window) { c.NodeID = 1 },
			func(c *taskrow.Window) { c.UserID = 1 },
			func(c *taskrow.Window) { c.Text = "a%_b" },
			func(c *taskrow.Window) { c.NodeID, c.UserID, c.Text = 1, 1, "x" },
			func(c *taskrow.Window) {
				c.Mode, c.At, c.ID, c.Limit = taskrow.BoundBefore, base.Add(-time.Hour), "5", 21
			},
			func(c *taskrow.Window) {
				c.Mode, c.At, c.ID, c.Limit = taskrow.BoundAtOrBefore, base.Add(-time.Hour), "5", 21
			},
			func(c *taskrow.Window) {
				c.Mode, c.At, c.ID, c.Limit = taskrow.BoundTuple, base.Add(-time.Hour), "5", 21
			},
			func(c *taskrow.Window) {
				c.Mode, c.At, c.ID, c.NodeID, c.Text = taskrow.BoundTuple, base.Add(-time.Hour), "5", 1, "z"
			},
		} {
			c := w
			f(&c)
			if slow(c) == deep {
				out = append(out, c)
			}
		}
		return out
	}
	run := func(name string, active, ended []string, read func(taskrow.Window) error) {
		for _, w := range variants(name, taskrow.Window{ActiveStates: active, EndedStates: ended, Since: since}) {
			if err := read(w); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
	for _, o := range tcOwners() {
		o := o
		run(o.name, o.active, o.ended, func(w taskrow.Window) error { _, err := o.read(st, w); return err })
	}
	run("benchmark runs of a node", []string{"pending", "running"}, []string{"done"}, func(w taskrow.Window) error {
		_, err := st.BenchmarkTasksAcrossTenants(w, "node-uuid-1")
		return err
	})
}

// tcWindowPlans explains the statements the window reads issue over a row of
// each owner: the first pages, or with deep the pages after them.
func tcWindowPlans(t *testing.T, deep bool) {
	t.Helper()
	st := newTestStore(t)
	base := tcBase()
	for _, o := range tcOwners() {
		o.insert(t, st, tcRow{n: 1, state: o.active[0], at: base.Add(-time.Hour), node: 1})
		o.insert(t, st, tcRow{n: 2, state: o.ended[0], at: base.Add(-time.Hour), node: 1})
	}
	statements := tcCapture(t, st)
	tcExerciseWindows(t, st, base, deep)
	checked := 0
	for _, s := range statements() {
		if !strings.HasPrefix(s.sql, "SELECT") {
			continue
		}
		plan := tcPlan(t, st, s)
		// The rows-in-progress half reads the few rows of the state index
		// and may sort them; so may the ended half of the owners that lead
		// their index with the state (it reads the bounded range of it).
		// A LIKE over the model catalog cannot use an index.
		// A node's job runs are found by primary key through its ranks
		// (idx_app_job_run_ranks_node) and sorted: the sort is over that
		// node's runs, which the instances' retention bounds.
		sortOK := tcActiveHalf(s.sql, "state") || tcActiveHalf(s.sql, "status") ||
			strings.Contains(s.sql, "FROM `model_files`") || strings.Contains(s.sql, "FROM `image_nodes`") ||
			strings.Contains(s.sql, "SELECT run_id FROM app_job_run_ranks WHERE node_id")
		tcCheckPlan(t, s, plan, sortOK, "models")
		checked++
	}
	if checked < 10 {
		t.Fatalf("explained %d statements", checked)
	}
}

// Every query of the task windows is backed by an index: no table is read
// whole, and nothing sorts but the rows-in-progress half (the state test of
// the ended half is written +state so that its order comes from the time
// index).
func TestTaskCenterWindowQueriesUseTheirIndexes(t *testing.T) { tcWindowPlans(t, false) }

// The pages after the first (a cursor of time and ID) are read in index
// order too, so that a page costs its limit however deep
// it is and however long the window: SQLite plans "a OR (b AND c)" as a
// multi-index OR that collects every row of the range and sorts it, where
// the row value comparison (created_at, id) < (?, ?) walks the index.
func TestTaskCenterDeepPagesAndNodeFiltersUseIndexOrder(t *testing.T) { tcWindowPlans(t, true) }

// The ended half of each owner is read through the index the migration made
// for its time, and the half in progress through the state index: the plan
// names the index, not just any.
func TestTaskCenterWindowsReadThroughTheIndexesTheMigrationMade(t *testing.T) {
	st := newTestStore(t)
	base := tcBase()
	statements := tcCapture(t, st)
	since := base.Add(-7 * 24 * time.Hour)
	for _, o := range tcOwners() {
		if _, err := o.read(st, taskrow.Window{ActiveStates: o.active, EndedStates: o.ended, Since: since, Limit: 51}); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string][]string{
		"app_job_runs":      {"idx_app_job_runs_created", "idx_app_job_runs_state"},
		"batches":           {"idx_batches_created", "idx_batches_status"},
		"benchmark_runs":    {"idx_benchmark_runs_created", "idx_benchmark_runs_state"},
		"model_files":       {"idx_model_files_state_updated"},
		"image_nodes":       {"idx_image_nodes_state_updated"},
		"network_test_runs": {"idx_network_test_runs_started"},
	}
	plans := map[string]string{}
	for _, s := range statements() {
		table := regexp.MustCompile("FROM `?(\\w+)`?").FindStringSubmatch(s.sql)
		if table == nil || want[table[1]] == nil || !strings.Contains(s.sql, "LIMIT") {
			continue
		}
		plans[table[1]] += " || " + strings.Join(tcPlan(t, st, s), " | ")
	}
	for table, indexes := range want {
		for _, index := range indexes {
			if !strings.Contains(plans[table], index) {
				t.Errorf("%s is not read through %s: %s", table, index, plans[table])
			}
		}
	}
	for table, plan := range plans {
		t.Logf("%s: %s", table, plan)
	}
}

// The job run list, the dashboard's count and the lanes' residency read by
// index.
func TestTaskCenterAppJobRunReadsUseTheirIndexes(t *testing.T) {
	r := newTCRuns(t)
	statements := tcCapture(t, r.st)
	for _, f := range []approw.JobRunFilter{
		{}, {Limit: 20}, {Before: r.id(3), Limit: 20}, {Instances: []string{r.one.ID}}, {Instances: []string{r.one.ID}, Before: r.id(3)},
		{Apps: []string{"burn"}}, {Jobs: []string{"burn"}}, {States: []string{"failed", "succeeded"}},
		{States: []string{"running"}, Instances: []string{r.one.ID}, Apps: []string{"burn"}, Jobs: []string{"burn"}, Before: r.id(3), Limit: 5},
		{Group: "suite-1", Limit: 20}, {Group: "suite-1", Instances: []string{r.one.ID}, Before: r.id(3), Limit: 20},
	} {
		if _, err := r.st.AppJobRunList(f); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.st.CountActiveAppJobRuns(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.JobRunResidencyBetween([]uint{r.a.ID, r.b.ID}, r.base.Add(-time.Hour), r.base); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.NodeInferenceOccupantsAcrossTenants(r.a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AgentUpgradeItemPhaseCounts([]uint{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AppInstanceNames([]string{r.one.ID, r.two.ID, "app-0000000000ff"}); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, s := range statements() {
		if !strings.HasPrefix(s.sql, "SELECT") {
			continue
		}
		plan := tcPlan(t, r.st, s)
		// The count groups the few rows of the state index; the residency
		// sorts the runs of the asked nodes' ranks, which it reads by
		// primary key (at most the node's retained runs); the others sort
		// nothing.
		sortOK := strings.Contains(s.sql, "GROUP BY") || strings.Contains(s.sql, "FROM `app_job_runs` WHERE id IN (?")
		tcCheckPlan(t, s, plan, sortOK)
		checked++
	}
	if checked < 20 {
		t.Fatalf("explained %d statements", checked)
	}
}

// A node's page of the cluster's job runs reads the node's runs through its
// ranks by index, never the whole table: they are sorted when the page is
// cut, so a page costs the runs the node holds records of (bounded by each
// instance's retention), not its limit. The plan must not scan.
func TestTaskCenterJobRunListOfANodeUsesIndexOrder(t *testing.T) {
	r := newTCRuns(t)
	statements := tcCapture(t, r.st)
	for _, f := range []approw.JobRunFilter{
		{NodeID: r.a.ID, Limit: 20}, {NodeID: r.a.ID, Before: r.id(3), Limit: 20},
		{NodeID: r.a.ID, States: []string{"running"}, Instances: []string{r.one.ID}, Apps: []string{"burn"}, Jobs: []string{"burn"}, Limit: 5},
	} {
		if _, err := r.st.AppJobRunList(f); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range statements() {
		if strings.HasPrefix(s.sql, "SELECT") && strings.Contains(s.sql, "ORDER BY created_at DESC") {
			tcCheckPlan(t, s, tcPlan(t, r.st, s), strings.Contains(s.sql, "SELECT run_id FROM app_job_run_ranks WHERE node_id"))
		}
	}
}
