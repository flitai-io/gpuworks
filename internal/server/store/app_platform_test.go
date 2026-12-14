package store

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// grantedApp declares console_origin (web.base_path), gateway and calls.
const grantedApp = `name: notes
x-gpuworks:
  schema: 2
  title: {en: Notes, zh: 笔记}
  description: {en: Notes, zh: 笔记}
services:
  web:
    image: example/notes:1
    environment:
      U: ${GPUWORKS_APPS_URL:-}
    x-gpuworks:
      web: {base_path: true}
      gateway: true
      calls: true
`

// oldAppsDB is a database at the shape migration 323 left, holding apps
// installed under the trusted switch: a trusted one, an untrusted one, and
// a trusted one whose file no longer parses.
func oldAppsDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := appsDB(t)
	var through []migration
	for _, m := range migrations {
		if m.Version >= 320 && m.Version <= 323 {
			through = append(through, m)
		}
	}
	if err := migrateDB(db, through); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, row := range []installedAppV259{
		{Name: "notes", Source: approw.SourceImported, Trusted: true, Compose: grantedApp, CreatedAt: now, UpdatedAt: now},
		{Name: "other", Source: approw.SourceImported, Trusted: false, Compose: strings.Replace(grantedApp, "name: notes", "name: other", 1), CreatedAt: now, UpdatedAt: now},
		{Name: "broken", Source: approw.SourceBuiltin, Trusted: true, Compose: "name: broken\n", CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func appGrantsOf(t *testing.T, db *gorm.DB) map[string][]string {
	t.Helper()
	got, err := appGrants(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Migration 325 turns the trusted switch into grants: an app keeps every
// risky capability its file declares, console_origin only when it was
// trusted; a file that no longer parses keeps console_origin when trusted.
// The trusted column is dropped. It runs again without a change.
func TestAppGrantsMigrationKeepsWhatAdministratorsAllowed(t *testing.T) {
	db := oldAppsDB(t)
	m := migrationByName(t, "app_grants")
	if m.Version != 325 {
		t.Fatalf("app_grants is migration %d", m.Version)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"notes":  {appspec.CapCalls, appspec.CapConsoleOrigin, appspec.CapGateway},
		"other":  {appspec.CapCalls, appspec.CapGateway},
		"broken": {appspec.CapConsoleOrigin},
	}
	if got := appGrantsOf(t, db); !reflect.DeepEqual(got, want) {
		t.Fatalf("grants = %v", got)
	}
	if db.Migrator().HasColumn("apps", "trusted") {
		t.Fatal("apps.trusted survived")
	}
	var apps []installedAppV266
	if err := db.Order("name").Find(&apps).Error; err != nil || len(apps) != 3 || apps[1].Compose != grantedApp {
		t.Fatalf("apps = %+v %v", apps, err)
	}
	if err := m.Apply(db); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if got := appGrantsOf(t, db); !reflect.DeepEqual(got, want) {
		t.Fatalf("grants after a second apply = %v", got)
	}
}

// A failure after the change rolls back the grants, the dropped column and
// the marker; the retried migration then succeeds.
func TestAppGrantsMigrationRollsBack(t *testing.T) {
	db := oldAppsDB(t)
	m := migrationByName(t, "app_grants")
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected failure after the schema change")
	}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("the injected failure did not fail the migration")
	}
	var markers int64
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 0 || !db.Migrator().HasColumn("apps", "trusted") || db.Migrator().HasTable(&AppGrant{}) {
		t.Fatalf("markers=%d trusted=%v grants table=%v after the rollback", markers, db.Migrator().HasColumn("apps", "trusted"), db.Migrator().HasTable(&AppGrant{}))
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(appGrantsOf(t, db)) != 3 {
		t.Fatal("the retried migration granted nothing")
	}
}

// Migrations 326 and 327: an existing run reads as created through the
// console, by no known account, in no group; the group index and the
// result tables exist; both run again without a change, and roll back
// with their marker.
func TestJobRunOriginAndResultsMigrations(t *testing.T) {
	db := oldJobRunsDB(t)
	if err := migrateDB(db, []migration{migrationByName(t, "app_job_run_ranks")}); err != nil {
		t.Fatal(err)
	}
	origin, results := migrationByName(t, "app_job_run_origin"), migrationByName(t, "app_job_run_results")
	if origin.Version != 326 || results.Version != 327 {
		t.Fatalf("versions %d %d", origin.Version, results.Version)
	}
	failing := origin
	failing.Apply = func(tx *gorm.DB) error {
		if err := origin.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected")
	}
	if err := migrateDB(db, []migration{failing}); err == nil || db.Migrator().HasColumn("app_job_runs", "group_name") {
		t.Fatalf("rollback: %v", err)
	}
	if err := migrateDB(db, []migration{origin, results}); err != nil {
		t.Fatal(err)
	}
	var run AppJobRun
	if err := db.Where("id = ?", "jobrun-000000000001").First(&run).Error; err != nil || run.CreatedVia != approw.CreatedViaConsole ||
		run.CreatedBy != 0 || run.GroupName != "" {
		t.Fatalf("run = %+v %v", run, err)
	}
	if !db.Migrator().HasIndex("app_job_runs", "idx_app_job_runs_group") {
		t.Fatal("idx_app_job_runs_group is missing")
	}
	for _, model := range []any{&AppJobRunResult{}, &AppJobRunCheck{}, &AppJobRunCheckValue{}} {
		if !db.Migrator().HasTable(model) {
			t.Fatalf("%T has no table", model)
		}
	}
	if !db.Migrator().HasIndex(&AppJobRunCheck{}, "idx_app_job_run_checks_node") {
		t.Fatal("idx_app_job_run_checks_node is missing")
	}
	if err := origin.Apply(db); err != nil {
		t.Fatal(err)
	}
	if err := results.Apply(db); err != nil {
		t.Fatal(err)
	}
}

// Retention keeps the newest finished runs a whole group at a time: the
// group crossing the limit is kept whole, a group with a run that has not
// ended is never deleted, and past the overall cap the oldest finished
// groups go, whole.
func TestRetentionDeletesWholeGroups(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	run := func(id, group, state string, minute int) retainedRun {
		return retainedRun{ID: id, GroupName: group, State: state, CreatedAt: at.Add(time.Duration(minute) * time.Minute)}
	}
	ok, pending := proto.AppJobSucceeded, proto.AppJobPending
	// Newest first, as the store reads them.
	runs := []retainedRun{
		run("r9", "", ok, 9),
		run("r8", "g2", ok, 8), run("r7", "g2", ok, 7),
		run("r6", "g1", pending, 6), run("r1", "g1", ok, 1),
		run("r5", "", ok, 5),
		run("r4", "g0", ok, 4), run("r3", "g0", ok, 3),
		run("r2", "", ok, 2),
	}
	ids := func(rs []retainedRun) []string {
		var out []string
		for _, r := range rs {
			out = append(out, r.ID)
		}
		slices.Sort(out)
		return out
	}
	// Keep 2 finished runs: r9, then g2 (crosses the limit, kept whole); g1
	// has a pending run and stays; r5, g0 and r2 go.
	if got := ids(runsToPrune(runs, 2, 100)); !reflect.DeepEqual(got, []string{"r2", "r3", "r4", "r5"}) {
		t.Fatalf("pruned = %v", got)
	}
	// An overall cap of 4 runs: of the kept r9, g2 and g1 (5 runs), the
	// oldest finished group goes (g2; g1 has a run that has not ended).
	if got := ids(runsToPrune(runs, 2, 4)); !reflect.DeepEqual(got, []string{"r2", "r3", "r4", "r5", "r7", "r8"}) {
		t.Fatalf("pruned under the cap = %v", got)
	}
	if got := runsToPrune(runs, 100, 100); len(got) != 0 {
		t.Fatalf("nothing over the limits, pruned %v", got)
	}
}

// Creating runs prunes by the same rule in the store, deleting a group's
// runs with their rows, never part of a group.
func TestCreateAppJobRunPrunesWholeGroups(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < approw.MaxFinishedJobRuns+5; i++ {
		group := ""
		if i < 4 {
			group = "old"
		}
		id := fmt.Sprintf("jobrun-%012x", i+1)
		created, finished := base.Add(time.Duration(i)*time.Second), base.Add(time.Duration(i)*time.Second+time.Millisecond)
		row := AppJobRun{ID: id, InstanceID: inst.ID, App: "burn", Job: "burn", State: proto.AppJobSucceeded, NodeID: a.ID,
			GroupName: group, CreatedVia: approw.CreatedViaConsole, CreatedAt: created, FinishedAt: &finished, UpdatedAt: finished}
		if err := st.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		if err := st.db.Create(&AppJobRunResult{RunID: id, NodeID: a.ID, Verdict: appspec.VerdictPass, Consistent: true, CreatedAt: finished}).Error; err != nil {
			t.Fatal(err)
		}
	}
	created, err := st.CreateAppJobRun(newRun("jobrun-0000000fffff", inst, a.ID))
	if err != nil {
		t.Fatal(err)
	}
	// 205 finished: 201 runs of no group and group "old" (the 4 oldest).
	// The 200 newest are kept; the next run and the whole group go.
	if len(created.Pruned) != 5 {
		t.Fatalf("pruned %d runs: %+v", len(created.Pruned), created.Pruned)
	}
	var left, results int64
	st.db.Model(&AppJobRun{}).Where("group_name = ?", "old").Count(&left)
	st.db.Model(&AppJobRunResult{}).Where("run_id IN ?", []string{"jobrun-000000000001", "jobrun-000000000004"}).Count(&results)
	if left != 0 || results != 0 {
		t.Fatalf("group runs left %d, results left %d", left, results)
	}
}

// Rules pick cards inside the claim: count takes the lowest idle ones,
// all_idle every idle one, cards of another vendor or with too little
// memory are left out, too few is a *CardsShortError; equalize trims the
// ranks.
func TestCreateAppJobRunResolvesRules(t *testing.T) {
	st, a, b, inst := jobsStore(t)
	if err := st.db.Model(&GPU{}).Where("node_id = ? AND \"index\" = ?", a.ID, 3).Update("memory_total", int64(8<<30)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAppJobRun(newRun("jobrun-000000000a01", inst, a.ID, 0)); err != nil {
		t.Fatal(err)
	}
	rule := func(kind string, count int) approw.NewJobRun {
		in := newRun("jobrun-000000000a02", inst, a.ID)
		in.Ranks = []approw.NewJobRank{{NodeID: a.ID, Rule: &approw.CardRule{Kind: kind, Count: count, Min: 1}, MinMemoryBytes: 16 << 30}}
		return in
	}
	got, err := st.CreateAppJobRun(rule(approw.CardRuleCount, 1))
	if err != nil || !reflect.DeepEqual(got.Run.GPUIndexes, []int{1}) || got.Run.GPUCount != 1 {
		t.Fatalf("count 1 = %+v %v", got.Run, err)
	}
	all := rule(approw.CardRuleAllIdle, 0)
	all.ID = "jobrun-000000000a03"
	got, err = st.CreateAppJobRun(all)
	if err != nil || !reflect.DeepEqual(got.Run.GPUIndexes, []int{2}) {
		t.Fatalf("all_idle = %+v %v (card 3 has too little memory)", got.Run, err)
	}
	short := rule(approw.CardRuleCount, 1)
	short.ID = "jobrun-000000000a04"
	var e *approw.CardsShortError
	if _, err := st.CreateAppJobRun(short); !errors.As(err, &e) || e.Want != 1 || e.Idle != 0 {
		t.Fatalf("short = %v", err)
	}
	named := newRun("jobrun-000000000a05", inst, a.ID)
	named.Ranks = []approw.NewJobRank{{NodeID: a.ID, Cards: []approw.JobCard{{Index: 3}}, Vendors: []string{"ascend"}}}
	if _, err := st.CreateAppJobRun(named); claimReason(err) != approw.CardVendor {
		t.Fatalf("another vendor's card: %v", err)
	}
	for i := 0; i < 2; i++ {
		card := GPU{NodeID: b.ID, Index: i, Ident: fmt.Sprintf("GPU-b%d", i), Name: "H100", MemoryTotal: 80 << 30}
		if err := st.db.Create(&card).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := st.db.Model(&AppJobRunCard{}).Where("held").Update("held", false).Error; err != nil {
		t.Fatal(err)
	}
	two := func(equalize bool) approw.NewJobRun {
		in := newRun("jobrun-000000000a06", inst, a.ID)
		r := &approw.CardRule{Kind: approw.CardRuleAllIdle, Min: 1, Equalize: equalize}
		in.Ranks = []approw.NewJobRank{{NodeID: a.ID, Rule: r}, {NodeID: b.ID, Rule: r}}
		return in
	}
	var mismatch *approw.RankCardsMismatchError
	if _, err := st.CreateAppJobRun(two(false)); !errors.As(err, &mismatch) || mismatch.Rank != 1 || mismatch.Given != 2 || mismatch.Want != 4 {
		t.Fatalf("unequal ranks: %v", err)
	}
	got, err = st.CreateAppJobRun(two(true))
	if err != nil || got.Run.GPUCount != 2 || !reflect.DeepEqual(got.Run.Ranks[0].GPUIndexes, []int{0, 1}) || !reflect.DeepEqual(got.Run.Ranks[1].GPUIndexes, []int{0, 1}) {
		t.Fatalf("equalized = %+v %v", got.Run, err)
	}
}

// A final report's result file is checked and stored in typed rows with
// the rank's end, read back whole for the run, as a summary in a listing,
// and per card for the node; a file that breaks the schema is stored as
// its problem.
func TestResultFilesAreStoredTyped(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	if _, err := st.CreateAppJobRun(newRun("jobrun-000000000b01", inst, a.ID, 0, 1)); err != nil {
		t.Fatal(err)
	}
	file := `{"schema":1,"verdict":"warn","headline":{"label":{"en":"Max temperature"},"value":91,"unit":"C"},
	  "checks":[{"id":"temp","status":"warn","entity":{"kind":"gpu","gpu_index":1},"code":"HOT","params":{"b":"2","a":"1"},
	             "metrics":[{"name":"t","value":91,"unit":"C"},{"name":"u","value":0.5}]},
	            {"id":"node","status":"pass","entity":{"kind":"node"}}]}`
	code := 0
	st0 := proto.AppJobRunStatus{ID: "jobrun-000000000b01", State: proto.AppJobSucceeded, ExitCode: &code, ResultFile: []byte(file)}
	if err := st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: a.ID, Status: st0}}); err != nil {
		t.Fatal(err)
	}
	run, err := st.AppJobRunByID("jobrun-000000000b01")
	if err != nil || len(run.Results) != 1 {
		t.Fatalf("run = %+v %v", run.Results, err)
	}
	res := run.Results[0]
	want, _ := appspec.ParseResult([]byte(file))
	if !reflect.DeepEqual(*res.Result, want) || !res.Consistent || res.Problem != nil {
		t.Fatalf("result = %+v\nwant     %+v", *res.Result, want)
	}
	list, _ := st.AppJobRunsForInstance(inst.ID, approw.JobRunFilter{}, 10, "")
	if len(list) != 1 || list[0].Results[0].Result.Verdict != appspec.VerdictWarn || list[0].Results[0].Result.Headline == nil || len(list[0].Results[0].Result.Checks) != 0 {
		t.Fatalf("listing = %+v", list[0].Results)
	}
	checks, err := st.AppNodeGPUChecks(a.ID, 0)
	if err != nil || len(checks) != 1 || checks[0].GPUIndex != 1 || checks[0].Check.Code != "HOT" || len(checks[0].Check.Metrics) != 2 ||
		checks[0].App != "burn" || checks[0].InstanceID != inst.ID {
		t.Fatalf("node checks = %+v %v", checks, err)
	}

	if _, err := st.CreateAppJobRun(newRun("jobrun-000000000b02", inst, a.ID, 2)); err != nil {
		t.Fatal(err)
	}
	bad := proto.AppJobRunStatus{ID: "jobrun-000000000b02", State: proto.AppJobSucceeded, ExitCode: &code, ResultError: proto.AppJobResultTooLarge}
	if err := st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: a.ID, Status: bad}}); err != nil {
		t.Fatal(err)
	}
	run, _ = st.AppJobRunByID("jobrun-000000000b02")
	if len(run.Results) != 1 || run.Results[0].Result != nil || run.Results[0].Problem.Reason != appspec.ResultTooLarge {
		t.Fatalf("too large = %+v", run.Results)
	}
	if _, err := st.DeleteAppJobRun("jobrun-000000000b01"); err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{&AppJobRunResult{}, &AppJobRunCheck{}, &AppJobRunCheckValue{}} {
		var n int64
		st.db.Model(model).Where("run_id = ?", "jobrun-000000000b01").Count(&n)
		if n != 0 {
			t.Fatalf("%T rows outlived their run", model)
		}
	}
}

// The new reads walk their indexes: a group's runs, a listing filtered by
// state, the runs an app started that have not ended, and a node's checks.
func TestJobRunReadsUseIndexes(t *testing.T) {
	st, _, _ := appsStore(t)
	plan := func(query string, args ...any) string {
		t.Helper()
		rows, err := st.db.Raw("EXPLAIN QUERY PLAN "+query, args...).Rows()
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			out = append(out, detail)
		}
		return strings.Join(out, "; ")
	}
	for _, tc := range []struct {
		query string
		args  []any
		want  string
	}{
		{"SELECT * FROM app_job_runs WHERE instance_id = ? AND group_name = ? ORDER BY created_at DESC, id DESC LIMIT 50", []any{"app-1", "g"}, "idx_app_job_runs_group"},
		{"SELECT id, state FROM app_job_runs WHERE instance_id = ? AND group_name = ? ORDER BY created_at, id", []any{"app-1", "g"}, "idx_app_job_runs_group"},
		{"SELECT * FROM app_job_runs WHERE instance_id = ? AND +state IN (?, ?) ORDER BY created_at DESC, id DESC LIMIT 50", []any{"app-1", "pending", "running"}, "idx_app_job_runs_instance"},
		{"SELECT id, group_name, state, created_at FROM app_job_runs WHERE instance_id = ? ORDER BY created_at DESC, id DESC", []any{"app-1"}, "idx_app_job_runs_instance"},
		{"SELECT count(*) FROM app_job_runs WHERE instance_id = ? AND created_via = ? AND state IN (?, ?)", []any{"app-1", "app", "pending", "running"}, "app_job_runs"},
		{"SELECT * FROM app_job_run_checks WHERE node_id = ? AND gpu_index IS NOT NULL ORDER BY created_at DESC, run_id DESC, node_rank, seq LIMIT 500", []any{1}, "idx_app_job_run_checks_node"},
		{"SELECT * FROM app_grants WHERE app IN (?) ORDER BY app, capability", []any{"notes"}, "sqlite_autoindex_app_grants_1"},
		// A group's verdicts: its runs by the group index, their results by primary key.
		{"SELECT r.run_id, r.verdict FROM app_job_run_results AS r JOIN app_job_runs AS j ON j.id = r.run_id " +
			"WHERE j.instance_id = ? AND j.group_name = ? AND j.state IN (?, ?, ?) AND r.verdict <> ''",
			[]any{"app-1", "g", "succeeded", "failed", "canceled"}, "idx_app_job_runs_group"},
	} {
		got := plan(tc.query, tc.args...)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "SCAN app_job_runs") || strings.Contains(got, "SCAN app_job_run_checks") ||
			strings.Contains(got, "SCAN r") {
			t.Fatalf("%s: plan %q, want %s", tc.query, got, tc.want)
		}
	}
}
