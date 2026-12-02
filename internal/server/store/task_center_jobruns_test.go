package store

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// tcRuns is a store with the job runs of the task center tests, made by the
// store's own writers: node a (cards 0-3) and node b (cards 0-3), instance
// one of app burn on a and instance two of app other, and these runs (age
// when created):
//
//	r1 pending on a0 (1h)          r4 succeeded (2h)          r7 succeeded (10d)
//	r2 running on a1 (30d)         r5 failed (3h)             r8 succeeded over a3 and b0 (5h)
//	r3 canceling on a2 (90m)       r6 canceled (4h)           r9 running on b1 (30m)
//	r10 succeeded, job convert of instance two, no cards (6h)
type tcRuns struct {
	st        *Store
	a, b      *Node
	one, two  approw.Instance
	base      time.Time
	createdAt map[int]time.Time
}

func (r *tcRuns) id(n int) string { return fmt.Sprintf("jobrun-%012d", n) }

func (r *tcRuns) ids(ns ...int) []string {
	out := make([]string, 0, len(ns))
	for _, n := range ns {
		out = append(out, r.id(n))
	}
	return out
}

func (r *tcRuns) report(t *testing.T, n int, node *Node, state string) {
	t.Helper()
	status := proto.AppJobRunStatus{ID: r.id(n), State: state}
	if proto.AppJobRunFinal(state) {
		zero := 0
		status.ExitCode = &zero
	}
	if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: node.ID, Status: status}}); err != nil {
		t.Fatal(err)
	}
}

func newTCRuns(t *testing.T) *tcRuns {
	t.Helper()
	st, a, b, one := jobsStore(t)
	for i := 0; i < 4; i++ {
		card := GPU{NodeID: b.ID, Index: i, Ident: fmt.Sprintf("GPU-b%d", i), Name: "H100", MemoryTotal: 80 << 30}
		if err := st.db.Create(&card).Error; err != nil {
			t.Fatal(err)
		}
	}
	putApp(t, st, "other", "v1")
	two := newInstance(t, st, "app-000000000002", "other-inst", "other", b.ID)
	r := &tcRuns{st: st, a: a, b: b, one: one, two: two, base: tcBase(), createdAt: map[int]time.Time{}}
	create := func(n int, in approw.NewJobRun, age time.Duration) {
		t.Helper()
		if _, err := st.CreateAppJobRun(in); err != nil {
			t.Fatalf("run %d: %v", n, err)
		}
		r.createdAt[n] = r.base.Add(-age)
		// The writer stamps the time it ran; the tests place each run in
		// time the way a stored UTC time reads.
		if err := st.db.Exec("UPDATE app_job_runs SET created_at = ? WHERE id = ?", r.createdAt[n], r.id(n)).Error; err != nil {
			t.Fatal(err)
		}
	}
	run := func(n int, node *Node, cards ...int) approw.NewJobRun { return newRun(r.id(n), one, node.ID, cards...) }

	create(1, run(1, a, 0), time.Hour)
	create(2, run(2, a, 1), 30*24*time.Hour)
	r.report(t, 2, a, proto.AppJobRunning)
	create(3, run(3, a, 2), 90*time.Minute)
	r.report(t, 3, a, proto.AppJobRunning)
	if _, changed, err := st.CancelAppJobRun(r.id(3), false); err != nil || !changed {
		t.Fatalf("cancel r3: %v %v", changed, err)
	}
	create(9, run(9, b, 1), 30*time.Minute)
	r.report(t, 9, b, proto.AppJobRunning)

	create(4, run(4, a, 3), 2*time.Hour)
	r.report(t, 4, a, proto.AppJobRunning)
	r.report(t, 4, a, proto.AppJobSucceeded)
	create(5, run(5, a, 3), 3*time.Hour)
	if ok, err := st.EndAppJobRun(r.id(5), proto.AppJobFailed, proto.ErrorAppJobNodeLost, "the node went away"); err != nil || !ok {
		t.Fatalf("fail r5: %v %v", ok, err)
	}
	create(6, run(6, a, 3), 4*time.Hour)
	if _, changed, err := st.CancelAppJobRun(r.id(6), true); err != nil || !changed {
		t.Fatalf("cancel r6: %v %v", changed, err)
	}
	create(7, run(7, a, 3), 10*24*time.Hour)
	if ok, err := st.EndAppJobRun(r.id(7), proto.AppJobSucceeded, "", ""); err != nil || !ok {
		t.Fatalf("end r7: %v %v", ok, err)
	}
	multi := approw.NewJobRun{ID: r.id(8), InstanceID: one.ID, App: one.App, Job: "burn", GPUCount: 1, Image: "example/burn:1",
		Ranks: []approw.NewJobRank{{NodeID: a.ID, Cards: []approw.JobCard{{Index: 3}}}, {NodeID: b.ID, Cards: []approw.JobCard{{Index: 0}}}}}
	create(8, multi, 5*time.Hour)
	if ok, err := st.EndAppJobRun(r.id(8), proto.AppJobSucceeded, "", ""); err != nil || !ok {
		t.Fatalf("end r8: %v %v", ok, err)
	}
	cpu := approw.NewJobRun{ID: r.id(10), InstanceID: two.ID, App: two.App, Job: "convert", NodeID: a.ID, Image: "example/other:1"}
	create(10, cpu, 6*time.Hour)
	if ok, err := st.EndAppJobRun(r.id(10), proto.AppJobSucceeded, "", ""); err != nil || !ok {
		t.Fatalf("end r10: %v %v", ok, err)
	}
	return r
}

func tcRunIDs(runs []approw.JobRun) []string {
	out := make([]string, 0, len(runs))
	for _, r := range runs {
		out = append(out, r.ID)
	}
	return out
}

func (r *tcRuns) window(extra func(*taskrow.Window)) taskrow.Window {
	w := taskrow.Window{
		ActiveStates: appJobActiveStates,
		EndedStates:  []string{proto.AppJobSucceeded, proto.AppJobFailed, proto.AppJobCanceled},
		Since:        r.base.Add(-7 * 24 * time.Hour),
	}
	if extra != nil {
		extra(&w)
	}
	return w
}

// The runs the store's writers made read back through the window as the
// task center needs them: the runs in progress at any age, then the ended
// ones of the last seven days, each newest first, with their ranks and
// cards (the cards a run held, still named after it ended) but not their
// parameters.
func TestTaskWindowAppJobRunsAsTheWritersLeaveThem(t *testing.T) {
	r := newTCRuns(t)
	runs, err := r.st.AppJobRunTasks(r.window(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := tcRunIDs(runs), r.ids(9, 1, 3, 2, 4, 5, 6, 8, 10); !reflect.DeepEqual(got, want) {
		t.Fatalf("window = %v, want %v", got, want)
	}
	byID := map[string]approw.JobRun{}
	for _, run := range runs {
		byID[run.ID] = run
		if len(run.Params) != 0 {
			t.Errorf("%s was read with parameters %v", run.ID, run.Params)
		}
	}
	for n, want := range map[int]string{1: proto.AppJobPending, 2: proto.AppJobRunning, 3: proto.AppJobCanceling, 9: proto.AppJobRunning,
		4: proto.AppJobSucceeded, 5: proto.AppJobFailed, 6: proto.AppJobCanceled, 8: proto.AppJobSucceeded, 10: proto.AppJobSucceeded} {
		if got := byID[r.id(n)].State; got != want {
			t.Errorf("r%d state = %q, want %q", n, got, want)
		}
	}
	if f := byID[r.id(5)]; f.Code != proto.ErrorAppJobNodeLost || f.Message != "the node went away" || f.FinishedAt == nil {
		t.Errorf("failed run = %+v", f)
	}
	if byID[r.id(1)].FinishedAt != nil || byID[r.id(2)].FinishedAt != nil {
		t.Error("a run in progress has an end")
	}
	if !byID[r.id(2)].CreatedAt.Equal(r.createdAt[2]) {
		t.Errorf("r2 created = %v, want %v", byID[r.id(2)].CreatedAt, r.createdAt[2])
	}
	// The cards survive the run's end, rank by rank.
	if got := byID[r.id(4)].GPUIndexes; !reflect.DeepEqual(got, []int{3}) {
		t.Errorf("an ended run's cards = %v, want [3]", got)
	}
	multi := byID[r.id(8)]
	if len(multi.Ranks) != 2 || multi.Ranks[0].NodeID != r.a.ID || !reflect.DeepEqual(multi.Ranks[0].GPUIndexes, []int{3}) ||
		multi.Ranks[1].NodeID != r.b.ID || !reflect.DeepEqual(multi.Ranks[1].GPUIndexes, []int{0}) || !reflect.DeepEqual(multi.GPUIndexes, []int{3}) {
		t.Errorf("a run over two nodes = %+v", multi)
	}
	if cpu := byID[r.id(10)]; len(cpu.Ranks) != 1 || len(cpu.Ranks[0].GPUIndexes) != 0 {
		t.Errorf("a run without cards = %+v", cpu)
	}
}

// A node keeps the runs with a rank on it, any rank; the phase halves still
// apply.
func TestTaskWindowAppJobRunsOfANode(t *testing.T) {
	r := newTCRuns(t)
	for name, tc := range map[string]struct {
		node uint
		want []string
	}{
		"node a (rank 0 of most, rank 0 of the two-node run)": {r.a.ID, r.ids(1, 3, 2, 4, 5, 6, 8, 10)},
		"node b (rank 1 of the two-node run, r9)":             {r.b.ID, r.ids(9, 8)},
		"a node without runs":                                 {9999, nil},
	} {
		runs, err := r.st.AppJobRunTasks(r.window(func(w *taskrow.Window) { w.NodeID = tc.node }))
		if err != nil {
			t.Fatal(err)
		}
		if got := tcRunIDs(runs); !reflect.DeepEqual(got, tc.want) && !(len(got) == 0 && len(tc.want) == 0) {
			t.Errorf("%s = %v, want %v", name, got, tc.want)
		}
	}
}

// The phase halves the filter asks for are the halves read, a limit cuts
// each, and a user filter is ignored (runs belong to no user).
func TestTaskWindowAppJobRunsPhasesLimitAndUser(t *testing.T) {
	r := newTCRuns(t)
	got := func(extra func(*taskrow.Window)) []string {
		runs, err := r.st.AppJobRunTasks(r.window(extra))
		if err != nil {
			t.Fatal(err)
		}
		return tcRunIDs(runs)
	}
	if g := got(func(w *taskrow.Window) { w.EndedStates = nil }); !reflect.DeepEqual(g, r.ids(9, 1, 3, 2)) {
		t.Errorf("in progress = %v", g)
	}
	if g := got(func(w *taskrow.Window) { w.ActiveStates, w.EndedStates = nil, []string{proto.AppJobFailed} }); !reflect.DeepEqual(g, r.ids(5)) {
		t.Errorf("failed = %v", g)
	}
	if g := got(func(w *taskrow.Window) { w.Limit = 2 }); !reflect.DeepEqual(g, r.ids(9, 1, 4, 5)) {
		t.Errorf("limit 2 = %v", g)
	}
	if g := got(func(w *taskrow.Window) { w.UserID = 77 }); len(g) != 9 {
		t.Errorf("a user filter changed the runs: %v", g)
	}
}

// Text keeps the runs whose app or job contains it; the LIKE wildcards % and
// _ and the escape character are matched as themselves.
func TestTaskWindowAppJobRunsTextMatchesLiterally(t *testing.T) {
	r := newTCRuns(t)
	at := r.base.Add(-time.Hour)
	for i, name := range [][2]string{{"100%pure", "train"}, {"100xpure", "train"}, {"plain", "run_a"}, {"plain", "runxa"}, {`back\slash`, "j"}} {
		id := fmt.Sprintf("jobrun-0000000010%02d", i)
		tcCreate(t, r.st, &AppJobRun{ID: id, InstanceID: r.one.ID, App: name[0], Job: name[1], State: proto.AppJobFailed, CreatedAt: at, UpdatedAt: at})
	}
	text := func(s string) []string {
		runs, err := r.st.AppJobRunTasks(r.window(func(w *taskrow.Window) { w.Text = s; w.EndedStates = []string{proto.AppJobFailed} }))
		if err != nil {
			t.Fatal(err)
		}
		return tcRunIDs(runs)
	}
	for in, want := range map[string][]string{
		"%":        {"jobrun-000000001000"},
		"0%p":      {"jobrun-000000001000"},
		"100":      {"jobrun-000000001001", "jobrun-000000001000"},
		"n_a":      {"jobrun-000000001002"},
		"_":        {"jobrun-000000001002"},
		`\`:        {"jobrun-000000001004"},
		`k\s`:      {"jobrun-000000001004"},
		"train":    {"jobrun-000000001001", "jobrun-000000001000"},
		"nomatch":  nil,
		"ack%slas": nil,
	} {
		got := text(in)
		if len(got) == 0 && len(want) == 0 {
			continue
		}
		// Equal times: newest first then ID descending.
		if !reflect.DeepEqual(got, want) {
			t.Errorf("text %q = %v, want %v", in, got, want)
		}
	}
	// A wildcard that would match everything matches nothing here: without
	// the escape "%" would also keep the fixture's own failed run r5.
	if got := text("%"); len(got) != 1 {
		t.Errorf("text %% kept %v", got)
	}
}

// AppJobRunList: the cluster's runs newest first with the filters, their
// parameters, and a cursor that is the last run of the previous page.
func TestAppJobRunListFiltersAndPages(t *testing.T) {
	r := newTCRuns(t)
	list := func(f approw.JobRunFilter) []string {
		t.Helper()
		runs, err := r.st.AppJobRunList(f)
		if err != nil {
			t.Fatal(err)
		}
		return tcRunIDs(runs)
	}
	all := r.ids(9, 1, 3, 4, 5, 6, 8, 10, 7, 2)
	if got := list(approw.JobRunFilter{}); !reflect.DeepEqual(got, all) {
		t.Fatalf("all = %v, want %v", got, all)
	}
	// Parameters are read here (unlike the task window).
	runs, _ := r.st.AppJobRunList(approw.JobRunFilter{Limit: 1})
	if len(runs) != 1 || len(runs[0].Params) != 1 || runs[0].Params[0].Name != "DURATION" {
		t.Errorf("a listed run's parameters = %+v", runs)
	}
	for name, tc := range map[string]struct {
		f    approw.JobRunFilter
		want []string
	}{
		"an instance":     {approw.JobRunFilter{Instances: []string{r.two.ID}}, r.ids(10)},
		"two instances":   {approw.JobRunFilter{Instances: []string{r.two.ID, r.one.ID}}, all},
		"an app":          {approw.JobRunFilter{Apps: []string{"other"}}, r.ids(10)},
		"a job":           {approw.JobRunFilter{Jobs: []string{"convert"}}, r.ids(10)},
		"a state":         {approw.JobRunFilter{States: []string{proto.AppJobFailed}}, r.ids(5)},
		"two states":      {approw.JobRunFilter{States: []string{proto.AppJobPending, proto.AppJobRunning}}, r.ids(9, 1, 2)},
		"a node":          {approw.JobRunFilter{NodeID: r.b.ID}, r.ids(9, 8)},
		"filters meeting": {approw.JobRunFilter{NodeID: r.a.ID, States: []string{proto.AppJobSucceeded}, Jobs: []string{"burn"}}, r.ids(4, 8, 7)},
		"no match":        {approw.JobRunFilter{Apps: []string{"nothing"}}, nil},
	} {
		if got := list(tc.f); !reflect.DeepEqual(got, tc.want) && !(len(got) == 0 && len(tc.want) == 0) {
			t.Errorf("%s = %v, want %v", name, got, tc.want)
		}
	}
	// A run group: one instance's runs that carry the name, alone or with
	// the instance named (the group index orders that page).
	if err := r.st.db.Model(&AppJobRun{}).Where("id IN ?", r.ids(4, 8)).Update("group_name", "suite-1").Error; err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]approw.JobRunFilter{
		"a group":                {Group: "suite-1"},
		"a group of an instance": {Group: "suite-1", Instances: []string{r.one.ID}},
	} {
		if got := list(f); !reflect.DeepEqual(got, r.ids(4, 8)) {
			t.Errorf("%s = %v", name, got)
		}
	}
	if got := list(approw.JobRunFilter{Group: "suite-1", Instances: []string{r.two.ID}}); len(got) != 0 {
		t.Errorf("a group of another instance = %v", got)
	}
	// Pages of three after each page's last run walk every run once.
	var seen []string
	f := approw.JobRunFilter{Limit: 3}
	for {
		page := list(f)
		if len(page) == 0 {
			break
		}
		seen = append(seen, page...)
		f.Before = page[len(page)-1]
	}
	if !reflect.DeepEqual(seen, all) {
		t.Errorf("paged = %v, want %v", seen, all)
	}
	if got := list(approw.JobRunFilter{Before: r.id(8), Limit: 2}); !reflect.DeepEqual(got, r.ids(10, 7)) {
		t.Errorf("after r8 = %v", got)
	}
	// A cursor that is no run of the table is an error the service reads as
	// an unknown cursor; a cursor with filters that exclude it still cuts.
	if _, err := r.st.AppJobRunList(approw.JobRunFilter{Before: "jobrun-0000000000ff"}); !errors.Is(err, errAppRowNotFound) {
		t.Errorf("an unknown cursor = %v, want errAppRowNotFound", err)
	}
	if got := list(approw.JobRunFilter{Before: r.id(1), Apps: []string{"other"}}); !reflect.DeepEqual(got, r.ids(10)) {
		t.Errorf("a cursor that the filter excludes = %v", got)
	}
	// The page is capped.
	if got := list(approw.JobRunFilter{Limit: 100000}); len(got) != len(all) {
		t.Errorf("a large limit = %v", got)
	}
}

// Runs that have not ended are counted by state through the state index.
func TestCountActiveAppJobRunsByState(t *testing.T) {
	r := newTCRuns(t)
	got, err := r.st.CountActiveAppJobRuns()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{proto.AppJobPending: 1, proto.AppJobRunning: 2, proto.AppJobCanceling: 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("active = %v, want %v", got, want)
	}
	if _, changed, err := r.st.CancelAppJobRun(r.id(1), true); err != nil || !changed {
		t.Fatal(changed, err)
	}
	got, _ = r.st.CountActiveAppJobRuns()
	if _, ok := got[proto.AppJobPending]; ok || got[proto.AppJobRunning] != 2 {
		t.Errorf("after r1 was canceled: %v", got)
	}
	empty := newTestStore(t)
	if got, err := empty.CountActiveAppJobRuns(); err != nil || len(got) != 0 {
		t.Errorf("no runs = %v %v", got, err)
	}
}

// JobRunResidencyBetween: the runs that held cards of the asked nodes at any
// time in the range. A run is there from its creation to its end (open while
// it has not ended); only the cards of the asked nodes are named.
func TestJobRunResidencyBetweenOverlapsTheRange(t *testing.T) {
	r := newTCRuns(t)
	// Give the ended runs their ends: r4 ended 1h after its creation, and so
	// on; the others keep what the writers did.
	end := map[int]time.Duration{4: -time.Hour, 5: -150 * time.Minute, 6: -3 * time.Hour, 7: -9*24*time.Hour - 12*time.Hour, 8: -4 * time.Hour, 10: -5 * time.Hour}
	finish := map[int]time.Time{}
	for n, ago := range end {
		finish[n] = r.base.Add(ago)
		if err := r.st.db.Exec("UPDATE app_job_runs SET finished_at = ? WHERE id = ?", finish[n], r.id(n)).Error; err != nil {
			t.Fatal(err)
		}
	}
	residents := func(from, until time.Time, nodes ...uint) map[string]JobRunResidency {
		t.Helper()
		rows, err := r.st.JobRunResidencyBetween(nodes, from, until)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]JobRunResidency{}
		for _, row := range rows {
			if _, dup := out[row.RunID+fmt.Sprint(row.NodeID)]; dup {
				t.Errorf("run %s listed twice on node %d", row.RunID, row.NodeID)
			}
			out[row.RunID+fmt.Sprint(row.NodeID)] = row
		}
		return out
	}
	keys := func(m map[string]JobRunResidency) []string {
		var out []string
		for _, v := range m {
			out = append(out, fmt.Sprintf("%s@%d", strings.TrimPrefix(v.RunID, "jobrun-0000000000"), v.NodeID))
		}
		return sortedStrings(out)
	}
	a, b := r.a.ID, r.b.ID
	tag := func(n int, node uint) string { return fmt.Sprintf("%02d@%d", n, node) }

	// The last 2.5 hours on node a: r1 (still pending), r2 (running for 30
	// days), r3 (canceling), r4 (created 2h ago, ended 1h ago), r5 (created
	// 3h ago, ended 2.5h ago: ends exactly at the range start, so it is in);
	// r6 (ended 3h ago), r8 (ended 4h ago) are out.
	from, until := r.base.Add(-150*time.Minute), r.base
	got := residents(from, until, a)
	if want := []string{tag(1, a), tag(2, a), tag(3, a), tag(4, a), tag(5, a)}; !reflect.DeepEqual(keys(got), want) {
		t.Errorf("node a over 2.5h = %v, want %v", keys(got), want)
	}
	// A run that ended before the range is excluded, one still running is
	// included whatever its age.
	late := residents(r.base.Add(-59*time.Minute), until, a)
	if want := []string{tag(1, a), tag(2, a), tag(3, a)}; !reflect.DeepEqual(keys(late), want) {
		t.Errorf("node a over the last 59 minutes = %v, want %v", keys(late), want)
	}
	// Fields: the run, its app, job and instance name, the cards of that
	// node, its creation and its end (nil while running).
	r1 := got[r.id(1)+fmt.Sprint(a)]
	if r1.App != "burn" || r1.Job != "burn" || r1.InstanceName != r.one.Name || !reflect.DeepEqual(r1.GPUs, []int{0}) ||
		!r1.From.Equal(r.createdAt[1]) || r1.To != nil || r1.NodeID != a {
		t.Errorf("r1 residency = %+v", r1)
	}
	if r1.From.Location() != time.UTC {
		t.Errorf("From is in %v, want UTC", r1.From.Location())
	}
	r4 := got[r.id(4)+fmt.Sprint(a)]
	if r4.To == nil || !r4.To.Equal(finish[4]) || r4.To.Location() != time.UTC {
		t.Errorf("r4 ended at %v, want %v", r4.To, finish[4])
	}
	// The two-node run names each node's own cards, and only the asked
	// nodes'. Between 6h and 4h ago: r2 (running since 30 days ago), r6
	// (created exactly at the range end), r8 on both nodes; r10 holds no
	// card, r5 was created after the range, r7 ended before it.
	span := func(nodes ...uint) map[string]JobRunResidency {
		return residents(r.base.Add(-6*time.Hour), r.base.Add(-4*time.Hour), nodes...)
	}
	both := span(a, b)
	if want := []string{tag(2, a), tag(6, a), tag(8, a), tag(8, b)}; !reflect.DeepEqual(keys(both), want) {
		t.Errorf("nodes a and b between 6h and 4h ago = %v, want %v", keys(both), want)
	}
	if g := both[r.id(8)+fmt.Sprint(a)]; !reflect.DeepEqual(g.GPUs, []int{3}) {
		t.Errorf("r8 on a = %+v", g)
	}
	if g := both[r.id(8)+fmt.Sprint(b)]; !reflect.DeepEqual(g.GPUs, []int{0}) {
		t.Errorf("r8 on b = %+v", g)
	}
	if want, got := []string{tag(8, b)}, keys(span(b)); !reflect.DeepEqual(got, want) {
		t.Errorf("node b between 6h and 4h ago = %v, want %v", got, want)
	}
	// A range wholly before a run's creation excludes it; no nodes, no rows.
	if got := residents(r.base.Add(-40*24*time.Hour), r.base.Add(-31*24*time.Hour), a, b); len(got) != 0 {
		t.Errorf("a range before every run = %v", keys(got))
	}
	if rows, err := r.st.JobRunResidencyBetween(nil, from, until); err != nil || rows != nil {
		t.Errorf("no nodes = %v %v", rows, err)
	}
	if rows, err := r.st.JobRunResidencyBetween([]uint{9999}, from, until); err != nil || rows != nil {
		t.Errorf("a node without ranks = %v %v", rows, err)
	}
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
