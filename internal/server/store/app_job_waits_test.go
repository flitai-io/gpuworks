package store

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Migration 328 gives job runs waits, endpoint ports, progress and models:
// an existing run reads as created without a wait, with the default grace,
// no endpoint, no progress and no model; the partial indexes exist; a
// failure rolls back the columns and the marker; it runs again unchanged.
func TestJobRunWaitsMigration(t *testing.T) {
	db := oldJobRunsDB(t)
	for _, name := range []string{"app_job_run_ranks", "app_job_run_origin", "app_job_run_results"} {
		if err := migrateDB(db, []migration{migrationByName(t, name)}); err != nil {
			t.Fatal(err)
		}
	}
	m := migrationByName(t, "app_job_run_waits")
	if m.Version != 328 {
		t.Fatalf("app_job_run_waits is migration %d", m.Version)
	}
	if db.Migrator().HasColumn("app_job_run_ranks", "endpoint_port") {
		t.Fatal("the ranks table already has the new columns: migration 321 is not frozen")
	}
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected")
	}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("the injected failure did not fail the migration")
	}
	var markers int64
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 0 || db.Migrator().HasColumn("app_job_runs", "wait_deadline") || db.Migrator().HasColumn("app_job_run_ranks", "progress_at") ||
		db.Migrator().HasTable(&AppJobRunModel{}) {
		t.Fatal("the failed migration left a change behind")
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for table, cols := range map[string][]string{
		"app_job_runs":                 {"wait_deadline", "cancel_grace_seconds"},
		"app_job_run_ranks":            {"rule", "rule_count", "rule_equalize", "endpoint_port", "progress_step", "progress_total", "progress_eta_seconds", "progress_message_en", "progress_message_zh", "progress_at"},
		"app_job_run_progress_metrics": {"run_id", "node_rank", "seq", "name", "value", "unit"},
		"app_job_run_models":           {"run_id", "node_rank", "param", "model_id", "model_name", "host_path", "revision"},
	} {
		for _, col := range cols {
			if !db.Migrator().HasColumn(table, col) {
				t.Fatalf("%s.%s is missing", table, col)
			}
		}
	}
	for _, index := range []struct{ table, name string }{
		{"app_job_runs", "idx_app_job_runs_waiting"}, {"app_job_run_ranks", "idx_app_job_run_ranks_waiting"},
		{"app_job_run_ranks", "idx_app_job_run_ranks_endpoint"},
	} {
		if !db.Migrator().HasIndex(index.table, index.name) {
			t.Fatalf("%s is missing", index.name)
		}
	}
	var run AppJobRun
	if err := db.Where("id = ?", "jobrun-000000000002").First(&run).Error; err != nil || run.WaitDeadline != nil || run.CancelGraceSeconds != proto.DefaultAppJobCancelGrace {
		t.Fatalf("old run = %+v %v", run, err)
	}
	var rank AppJobRunRank
	if err := db.Where("run_id = ?", "jobrun-000000000002").First(&rank).Error; err != nil || rank.EndpointPort != 0 || rank.ProgressAt != nil || rank.Rule != "" {
		t.Fatalf("old rank = %+v %v", rank, err)
	}
	if err := m.Apply(db); err != nil {
		t.Fatalf("second apply: %v", err)
	}
}

// Migration 329 records models' app provenance: an existing model was
// registered by no app; it rolls back with its marker and runs again
// unchanged.
func TestModelAppProvenanceMigration(t *testing.T) {
	db := appsDB(t)
	if err := db.Exec(`CREATE TABLE models (id integer PRIMARY KEY, source text, source_id text, name text, created_at datetime, updated_at datetime)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO models (id, source, source_id, name) VALUES (1, 'local', 'qwen', 'Qwen')`).Error; err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "model_app_provenance")
	if m.Version != 329 {
		t.Fatalf("model_app_provenance is migration %d", m.Version)
	}
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected")
	}
	if err := migrateDB(db, []migration{failing}); err == nil || db.Migrator().HasColumn("models", "app_instance_id") {
		t.Fatalf("rollback: %v", err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	var row struct {
		AppInstanceID string
		AppJobRunID   string
	}
	if err := db.Raw(`SELECT app_instance_id, app_job_run_id FROM models WHERE id = 1`).Scan(&row).Error; err != nil || row.AppInstanceID != "" || row.AppJobRunID != "" {
		t.Fatalf("old model = %+v %v", row, err)
	}
	if !db.Migrator().HasIndex("models", "idx_models_app_instance_id") {
		t.Fatal("idx_models_app_instance_id is missing")
	}
	if err := m.Apply(db); err != nil {
		t.Fatalf("second apply: %v", err)
	}
}

func waitRun(id string, inst approw.Instance, node uint, cards ...int) approw.NewJobRun {
	in := newRun(id, inst, node, cards...)
	deadline := time.Now().Add(time.Hour)
	in.WaitDeadline = &deadline
	return in
}

// The queue is FIFO per card set: a run created with a wait whose cards are
// busy waits holding nothing; a later run for the same cards (waiting or
// not) finds them queued, while a run for other cards goes ahead; a rule
// waits for every card of its node; the earlier waiting run claims first.
func TestWaitingRunsQueueFirstInFirstOutPerCard(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000c0001", inst, a.ID, 0)); err != nil {
		t.Fatal(err)
	}
	// Without a wait a busy card is refused, as before.
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000c0002", inst, a.ID, 0)); claimReason(err) != approw.CardBusyJob {
		t.Fatalf("no wait: %v", err)
	}
	first, err := st.CreateAppJobRun(waitRun("jobrun-0000000c0003", inst, a.ID, 0))
	if err != nil || first.Run.State != proto.AppJobWaiting || len(first.Run.Cards) != 0 || !reflect.DeepEqual(first.Run.GPUIndexes, []int{0}) ||
		first.Run.Ranks[0].State != proto.AppJobWaiting || first.Run.WaitDeadline == nil {
		t.Fatalf("first waiting run = %+v %v", first.Run, err)
	}
	time.Sleep(2 * time.Millisecond)
	second, err := st.CreateAppJobRun(waitRun("jobrun-0000000c0004", inst, a.ID, 0))
	if err != nil || second.Run.State != proto.AppJobWaiting {
		t.Fatalf("second waiting run = %+v %v", second.Run, err)
	}
	// Card 1 is wanted by nobody: a run for it is not held up.
	if got, err := st.CreateAppJobRun(newRun("jobrun-0000000c0005", inst, a.ID, 1)); err != nil || got.Run.State != proto.AppJobPending {
		t.Fatalf("a run for another card = %+v %v", got.Run, err)
	}
	waiting, err := st.WaitingAppJobRuns(10)
	if err != nil || len(waiting) != 2 || waiting[0].ID != first.Run.ID || waiting[1].ID != second.Run.ID {
		t.Fatalf("waiting = %+v %v", waiting, err)
	}
	if _, err := st.EndAppJobRun("jobrun-0000000c0001", proto.AppJobSucceeded, "", ""); err != nil {
		t.Fatal(err)
	}
	// Card 0 is free now, and queued for the earlier run: a run without a
	// wait, and the later waiting run, find it queued.
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000c0006", inst, a.ID, 0)); claimReason(err) != approw.CardBusyQueued {
		t.Fatalf("a new run ahead of the queue: %v", err)
	}
	claim := func(run approw.JobRun) (approw.JobRun, error) {
		in := newRun(run.ID, inst, a.ID, run.GPUIndexes...)
		return st.ClaimWaitingAppJobRun(in)
	}
	if _, err := claim(second.Run); claimReason(err) != approw.CardBusyQueued {
		t.Fatalf("the later waiting run claimed first: %v", err)
	}
	if blocker := st.AppJobRunWaitBlocker(newRun(second.Run.ID, inst, a.ID, 0), second.Run.CreatedAt); claimReason(blocker) != approw.CardBusyQueued {
		t.Fatalf("blocker = %v", blocker)
	}
	claimed, err := claim(first.Run)
	if err != nil || claimed.State != proto.AppJobPending || len(claimed.Cards) != 1 || claimed.Ranks[0].State != proto.AppJobPending {
		t.Fatalf("claimed = %+v %v", claimed, err)
	}
	if _, err := claim(first.Run); !errors.Is(err, approw.ErrNotWaiting) {
		t.Fatalf("a second claim: %v", err)
	}
	if _, err := claim(second.Run); claimReason(err) != approw.CardBusyJob {
		t.Fatalf("the later run while the first holds the card: %v", err)
	}

	// A rule waits for every card of its node: no card of it is idle to a
	// later run.
	rule := waitRun("jobrun-0000000c0007", inst, a.ID)
	rule.Ranks = []approw.NewJobRank{{NodeID: a.ID, Rule: &approw.CardRule{Kind: approw.CardRuleCount, Count: 4, Min: 1}}}
	ruled, err := st.CreateAppJobRun(rule)
	if err != nil || ruled.Run.State != proto.AppJobWaiting || ruled.Run.Ranks[0].Rule == nil || ruled.Run.Ranks[0].Rule.Count != 4 {
		t.Fatalf("a rule's wait = %+v %v", ruled.Run, err)
	}
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000c0008", inst, a.ID, 3)); claimReason(err) != approw.CardBusyQueued {
		t.Fatalf("a card a rule waits for: %v", err)
	}
	cards, err := st.AppJobNodeCards(a.ID)
	if err != nil || cards[3].Busy != approw.CardBusyQueued {
		t.Fatalf("node cards = %+v %v", cards, err)
	}
	// Canceling a waiting run ends it at once and frees its place.
	if run, changed, err := st.CancelAppJobRun(ruled.Run.ID, true); err != nil || !changed || run.State != proto.AppJobCanceled || run.FinishedAt == nil {
		t.Fatalf("canceled = %+v %v", run, err)
	}
	if got, err := st.CreateAppJobRun(newRun("jobrun-0000000c0009", inst, a.ID, 3)); err != nil || got.Run.State != proto.AppJobPending {
		t.Fatalf("after the cancel = %+v %v", got.Run, err)
	}
}

// Past MaxWaitingRunsPerInstance an instance's run that would wait is
// refused; a card that is missing is refused at once, wait or not.
func TestWaitingRunsAreCapped(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000d0000", inst, a.ID, 0)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= approw.MaxWaitingRunsPerInstance; i++ {
		if _, err := st.CreateAppJobRun(waitRun(fmt.Sprintf("jobrun-0000000d%04x", i), inst, a.ID, 0)); err != nil {
			t.Fatal(err)
		}
	}
	var limit *approw.WaitLimitError
	if _, err := st.CreateAppJobRun(waitRun("jobrun-0000000dffff", inst, a.ID, 0)); !errors.As(err, &limit) ||
		limit.Scope != approw.WaitScopeInstance || limit.Limit != approw.MaxWaitingRunsPerInstance {
		t.Fatalf("past the cap: %v", err)
	}
	if _, err := st.CreateAppJobRun(waitRun("jobrun-0000000dfffe", inst, a.ID, 9)); claimReason(err) != approw.CardMissing {
		t.Fatalf("a missing card waits: %v", err)
	}
}

// A progress report replaces the rank's snapshot (metrics included) in the
// status batch's transaction and is announced to no one; an invalid file
// leaves the last snapshot; nothing is taken once the rank ended.
func TestProgressReplacesTheSnapshot(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000e0001", inst, a.ID, 0)); err != nil {
		t.Fatal(err)
	}
	report := func(state, progress string) {
		t.Helper()
		status := proto.AppJobRunStatus{ID: "jobrun-0000000e0001", State: state}
		if progress != "" {
			status.ProgressFile = []byte(progress)
		}
		if err := st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: a.ID, Status: status}}); err != nil {
			t.Fatal(err)
		}
	}
	report(proto.AppJobRunning, "")
	sub := st.Bus.Subscribe(16, approw.Topic)
	defer sub.Close()
	report(proto.AppJobRunning, `{"schema":1,"step":10,"total":100,"message":{"en":"warming up"},"metrics":[{"name":"loss","value":2.5},{"name":"lr","value":0.1}]}`)
	report(proto.AppJobRunning, `{"schema":1,"step":20,"total":100,"metrics":[{"name":"loss","value":1.5,"unit":"nats"}]}`)
	report(proto.AppJobRunning, `{"schema":1,"bogus":true}`)
	select {
	case ev := <-sub.C():
		t.Fatalf("a progress report was announced: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}
	run, err := st.AppJobRunByID("jobrun-0000000e0001")
	if err != nil {
		t.Fatal(err)
	}
	p := run.Ranks[0].Progress
	if p == nil || *p.Step != 20 || *p.Total != 100 || p.ETASeconds != nil || p.Message.EN != "" || len(p.Metrics) != 1 || p.Metrics[0].Unit != "nats" || p.UpdatedAt.IsZero() {
		t.Fatalf("progress = %+v", p)
	}
	code := 0
	if err := st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: a.ID, Status: proto.AppJobRunStatus{ID: "jobrun-0000000e0001", State: proto.AppJobSucceeded, ExitCode: &code}}}); err != nil {
		t.Fatal(err)
	}
	report(proto.AppJobRunning, `{"schema":1,"step":99}`)
	if run, _ := st.AppJobRunByID("jobrun-0000000e0001"); *run.Ranks[0].Progress.Step != 20 {
		t.Fatalf("progress after the end = %+v", run.Ranks[0].Progress)
	}
	if _, err := st.DeleteAppJobRun("jobrun-0000000e0001"); err != nil {
		t.Fatal(err)
	}
	var left int64
	st.db.Model(&AppJobRunProgressMetric{}).Where("run_id = ?", "jobrun-0000000e0001").Count(&left)
	if left != 0 {
		t.Fatal("progress metrics outlived their run")
	}
}

// A final report may carry the job's last progress: it is checked and kept
// with the end; an invalid one leaves the last snapshot and the end lands
// all the same.
func TestFinalReportCarriesTheLastProgress(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	code := 0
	for _, tc := range []struct {
		id, final string
		step      int64
	}{
		{"jobrun-0000000e0011", `{"schema":1,"step":147,"total":147,"message":{"en":"Finished 147/147 steps"}}`, 147},
		{"jobrun-0000000e0012", `{"schema":1,"bogus":true}`, 120},
	} {
		if _, err := st.CreateAppJobRun(newRun(tc.id, inst, a.ID, 0)); err != nil {
			t.Fatal(err)
		}
		reports := []proto.AppJobRunStatus{
			{ID: tc.id, State: proto.AppJobRunning, ProgressFile: []byte(`{"schema":1,"step":120,"total":147,"message":{"en":"Merging the adapter"}}`)},
			{ID: tc.id, State: proto.AppJobSucceeded, ExitCode: &code, ProgressFile: []byte(tc.final)},
		}
		for _, r := range reports {
			if err := st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: a.ID, Status: r}}); err != nil {
				t.Fatal(err)
			}
		}
		run, err := st.AppJobRunByID(tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if p := run.Ranks[0].Progress; run.State != proto.AppJobSucceeded || p == nil || *p.Step != tc.step {
			t.Fatalf("%s: run %s, progress = %+v", tc.id, run.State, p)
		}
	}
}

// A run's endpoint ports and models are stored with its ranks; a port held
// by a run that has not ended is refused to another, and free once the
// rank ended.
func TestEndpointPortsAndModelsAreTheRanks(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	in := newRun("jobrun-0000000f0001", inst, a.ID, 0)
	in.Ranks = []approw.NewJobRank{{NodeID: a.ID, Cards: []approw.JobCard{{Index: 0}}, EndpointPort: 29001,
		Models: []approw.JobModel{{Param: "MODEL", ModelID: 7, Name: "qwen", HostPath: "/data/qwen", Revision: "abc"}}}}
	created, err := st.CreateAppJobRun(in)
	if err != nil || created.Run.Ranks[0].EndpointPort != 29001 || len(created.Run.Ranks[0].Models) != 1 || created.Run.Ranks[0].Models[0].HostPath != "/data/qwen" {
		t.Fatalf("created = %+v %v", created.Run.Ranks, err)
	}
	if ports, err := st.AppJobMasterPorts(a.ID); err != nil || !ports[29001] {
		t.Fatalf("held ports = %v %v", ports, err)
	}
	other := newRun("jobrun-0000000f0002", inst, a.ID, 1)
	other.Ranks = []approw.NewJobRank{{NodeID: a.ID, Cards: []approw.JobCard{{Index: 1}}, EndpointPort: 29001}}
	if _, err := st.CreateAppJobRun(other); !errors.Is(err, approw.ErrMasterPortTaken) {
		t.Fatalf("a taken endpoint port: %v", err)
	}
	if _, err := st.EndAppJobRun(in.ID, proto.AppJobSucceeded, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAppJobRun(other); err != nil {
		t.Fatalf("the port once the rank ended: %v", err)
	}
}

// The reads the waits add walk their indexes.
func TestJobRunWaitReadsUseIndexes(t *testing.T) {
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
		{"SELECT * FROM " + waitingRuns + " WHERE " + waitingState + " ORDER BY created_at, id LIMIT 64", nil, "idx_app_job_runs_waiting"},
		{"SELECT instance_id FROM " + waitingRuns + " WHERE " + waitingState + " LIMIT 1000", nil, "idx_app_job_runs_waiting"},
		{"SELECT run_id, node_rank, rule FROM " + waitingRanks + " WHERE node_id = ? AND " + waitingState, []any{1}, "idx_app_job_run_ranks_waiting"},
		{"SELECT endpoint_port FROM app_job_run_ranks WHERE node_id = ? AND endpoint_port > 0 AND finished_at IS NULL", []any{1}, "idx_app_job_run_ranks_endpoint"},
		{"SELECT * FROM app_job_run_progress_metrics WHERE run_id IN (?, ?) ORDER BY run_id, node_rank, seq", []any{"a", "b"}, "app_job_run_progress_metrics"},
		{"SELECT * FROM app_job_run_models WHERE run_id IN (?, ?) ORDER BY run_id, node_rank, param", []any{"a", "b"}, "app_job_run_models"},
		{"SELECT id FROM models WHERE app_instance_id = ? ORDER BY id DESC", []any{"app-1"}, "idx_models_app_instance_id"},
		{"SELECT id, created_by FROM app_job_runs WHERE instance_id = ? AND group_name = ? ORDER BY created_at, id LIMIT 1", []any{"app-1", "g"}, "idx_app_job_runs_group"},
	} {
		got := plan(tc.query, tc.args...)
		if !strings.Contains(got, tc.want) || fullScan(got, "app_job_runs") || fullScan(got, "app_job_run_ranks") ||
			strings.Contains(got, "SCAN models") || strings.Contains(got, "TEMP B-TREE") {
			t.Fatalf("%s: plan %q, want %s", tc.query, got, tc.want)
		}
	}
}

// fullScan reports whether plan scans table other than through one of the
// partial indexes the waits add (which hold the waiting rows alone).
func fullScan(plan, table string) bool {
	return strings.Contains(plan, "SCAN "+table) && !strings.Contains(plan, "SCAN "+table+" USING INDEX idx_app_job_run")
}
