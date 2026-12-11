package store

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

func TestAppJobRunsMigrationAddsTheTablesAndIndexes(t *testing.T) {
	db := appsDB(t)
	m := migrationByName(t, "app_job_runs")
	if m.Version != 320 || LatestMigration() < m.Version {
		t.Fatalf("app_job_runs is migration %d, want 320 at or before the head (%d)", m.Version, LatestMigration())
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for table, cols := range map[string][]string{
		"app_job_runs": {"id", "instance_id", "app", "job", "state", "exit_code", "code", "message", "node_id", "gpu_count",
			"image", "content_digest", "created_at", "started_at", "finished_at", "updated_at"},
		"app_job_run_params": {"run_id", "name", "value"},
		"app_job_run_cards":  {"run_id", "gpu_index", "node_id", "ident", "held"},
	} {
		for _, col := range cols {
			if !db.Migrator().HasColumn(table, col) {
				t.Fatalf("%s.%s is missing", table, col)
			}
		}
	}
	for _, index := range []string{"idx_app_job_runs_instance", "idx_app_job_runs_node", "idx_app_job_runs_state"} {
		if !db.Migrator().HasIndex(&AppJobRun{}, index) {
			t.Fatalf("index %s is missing", index)
		}
	}
	if !db.Migrator().HasIndex(&AppJobRunCard{}, "idx_app_job_run_cards_held") {
		t.Fatal("the held cards' partial unique index is missing")
	}
	// A card is held by one run at a time; released rows repeat.
	for i, row := range []appJobRunCardV260{
		{RunID: "jobrun-000000000001", GPUIndex: 0, NodeID: 1, Held: false},
		{RunID: "jobrun-000000000002", GPUIndex: 0, NodeID: 1, Held: false},
		{RunID: "jobrun-000000000003", GPUIndex: 0, NodeID: 1, Held: true},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if err := db.Create(&appJobRunCardV260{RunID: "jobrun-000000000004", GPUIndex: 0, NodeID: 1, Held: true}).Error; err == nil {
		t.Fatal("a second run held a held card")
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	var markers int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers).Error; err != nil || markers != 1 {
		t.Fatalf("markers=%d err=%v", markers, err)
	}
	// Applying it again on the shape it made changes nothing.
	if err := m.Apply(db); err != nil {
		t.Fatalf("second apply: %v", err)
	}
}

func TestAppJobRunsMigrationRollsBackItsStepAndMarker(t *testing.T) {
	db := appsDB(t)
	m := migrationByName(t, "app_job_runs")
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return fmt.Errorf("injected failure after the schema change")
	}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("the injected failure did not fail the migration")
	}
	for _, table := range []string{"app_job_runs", "app_job_run_params", "app_job_run_cards"} {
		if db.Migrator().HasTable(table) {
			t.Fatalf("%s survived the rollback", table)
		}
	}
	var markers int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers).Error; err != nil || markers != 0 {
		t.Fatalf("markers=%d err=%v, want 0", markers, err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("the retried migration failed: %v", err)
	}
	if !db.Migrator().HasTable("app_job_run_cards") {
		t.Fatal("the retried migration made no app_job_run_cards")
	}
}

// jobsStore is appsStore with an app, an instance on node a and cards 0-3 on
// node a.
func jobsStore(t *testing.T) (*Store, *Node, *Node, approw.Instance) {
	t.Helper()
	st, a, b := appsStore(t)
	putApp(t, st, "burn", "v1")
	inst := newInstance(t, st, "app-000000000001", "burn", "burn", a.ID)
	for i := 0; i < 4; i++ {
		card := GPU{NodeID: a.ID, Index: i, Ident: fmt.Sprintf("GPU-a%d", i), Name: "H100", MemoryTotal: 80 << 30}
		if err := st.db.Create(&card).Error; err != nil {
			t.Fatal(err)
		}
	}
	return st, a, b, inst
}

func newRun(id string, inst approw.Instance, node uint, cards ...int) approw.NewJobRun {
	in := approw.NewJobRun{ID: id, InstanceID: inst.ID, App: inst.App, Job: "burn", NodeID: node, GPUCount: len(cards),
		Image: "example/burn:1", ContentDigest: strings.Repeat("a", 64), Params: []approw.JobParam{{Name: "DURATION", Value: "60"}}}
	for _, c := range cards {
		in.Cards = append(in.Cards, approw.JobCard{Index: c})
	}
	return in
}

func claimReason(err error) string {
	var busy *approw.CardClaimError
	if errors.As(err, &busy) {
		return busy.Reason
	}
	return ""
}

// A run claims idle cards only: a card any instance claims (awake or
// asleep), one used outside the platform, one an operator stopped, and one
// another run holds are refused with the reason; a failed instance's card is
// idle again.
func TestCreateAppJobRunClaimsOnlyIdleCards(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	awake := Instance{TenantID: DefaultTenantID, UUID: "i-awake", NodeID: a.ID, State: proto.InstRunning, GPUIndexes: "[0]"}
	asleep := Instance{TenantID: DefaultTenantID, UUID: "i-asleep", NodeID: a.ID, State: proto.InstRunning, SleepLevel: 1, GPUIndexes: "[1]"}
	failed := Instance{TenantID: DefaultTenantID, UUID: "i-failed", NodeID: a.ID, State: proto.InstFailed, GPUIndexes: "[2]"}
	for _, in := range []*Instance{&awake, &asleep, &failed} {
		if err := st.db.Create(in).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		card int
		want string
	}{{0, approw.CardBusyInstance}, {1, approw.CardBusyInstance}, {7, "missing"}} {
		if _, err := st.CreateAppJobRun(newRun("jobrun-00000000000a", inst, a.ID, tc.card)); claimReason(err) != tc.want {
			t.Fatalf("card %d: err = %v, want reason %s", tc.card, err, tc.want)
		}
	}
	created, err := st.CreateAppJobRun(newRun("jobrun-00000000000b", inst, a.ID, 2))
	if err != nil {
		t.Fatalf("a failed instance's card: %v", err)
	}
	if created.Run.State != proto.AppJobPending || len(created.Run.Cards) != 1 || created.Run.Cards[0].Ident != "GPU-a2" ||
		len(created.Run.Params) != 1 || created.Run.Params[0].Value != "60" {
		t.Fatalf("created = %+v", created.Run)
	}
	if _, err := st.CreateAppJobRun(newRun("jobrun-00000000000c", inst, a.ID, 2)); claimReason(err) != approw.CardBusyJob {
		t.Fatalf("a held card: %v", err)
	}
	foreign := `[{"pid":7,"name":"python3","memory_bytes":1073741824}]`
	if err := st.db.Model(&GPU{}).Where("node_id = ? AND `index` = 3", a.ID).Update("foreign_processes", foreign).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAppJobRun(newRun("jobrun-00000000000d", inst, a.ID, 3)); claimReason(err) != approw.CardBusyForeign {
		t.Fatalf("a foreign-held card: %v", err)
	}
	if err := st.db.Model(&GPU{}).Where("node_id = ? AND `index` = 3", a.ID).
		Updates(map[string]any{"foreign_processes": "", "scheduling_stopped": true}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAppJobRun(newRun("jobrun-00000000000e", inst, a.ID, 3)); claimReason(err) != approw.CardBusyUnusable {
		t.Fatalf("a stopped card: %v", err)
	}
	if _, err := st.CreateAppJobRun(newRun("jobrun-00000000000f", approw.Instance{ID: "app-0000000000ff", App: "burn"}, a.ID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a missing instance: %v", err)
	}
	var runs int64
	st.db.Model(&AppJobRun{}).Count(&runs)
	if runs != 1 {
		t.Fatalf("%d runs stored, want only the one that claimed its card", runs)
	}
}

// Two runs asking for one card at once: exactly one commits.
func TestConcurrentAppJobRunsForOneCardHaveOneWinner(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	const racers = 8
	var wg sync.WaitGroup
	errs := make([]error, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = st.CreateAppJobRun(newRun(fmt.Sprintf("jobrun-0000000001%02d", i), inst, a.ID, 1))
		}(i)
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case claimReason(err) != approw.CardBusyJob:
			t.Fatalf("a loser failed otherwise: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d runs won the card, want exactly 1", won)
	}
	held, err := st.JobRunCardsForNode(a.ID)
	if err != nil || len(held) != 1 {
		t.Fatalf("held = %v %v", held, err)
	}
}

// An instance is never created on a card a run holds; once the run ends the
// card takes one again.
func TestInstanceCreationRefusesACardAJobRunHolds(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	if _, err := st.CreateAppJobRun(newRun("jobrun-000000000001", inst, a.ID, 0, 1)); err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&Deployment{Name: "beside", ServedName: "beside", NodeID: a.ID, State: DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&Instance{TenantID: DefaultTenantID, DeploymentID: dep.ID, UUID: "i-1", NodeID: a.ID, GPUIndexes: "[1,2]"}); !errors.Is(err, ErrCardHeldByJobRun) {
		t.Fatalf("instance on a held card: %v", err)
	}
	if _, err := st.CreateInstance(&Instance{TenantID: DefaultTenantID, DeploymentID: dep.ID, UUID: "i-2", NodeID: a.ID, GPUIndexes: "[2]"}); err != nil {
		t.Fatalf("instance on a free card: %v", err)
	}
	if wrote, err := st.EndAppJobRun("jobrun-000000000001", proto.AppJobFailed, proto.ErrorAppJobNodeLost, "gone"); err != nil || !wrote {
		t.Fatalf("end = %v %v", wrote, err)
	}
	if _, err := st.CreateInstance(&Instance{TenantID: DefaultTenantID, DeploymentID: dep.ID, UUID: "i-3", NodeID: a.ID, GPUIndexes: "[1]"}); err != nil {
		t.Fatalf("instance on a released card: %v", err)
	}
	run, err := st.AppJobRunByID("jobrun-000000000001")
	if err != nil || len(run.Cards) != 0 || fmt.Sprint(run.GPUIndexes) != "[0 1]" || run.FinishedAt == nil {
		t.Fatalf("ended run = %+v %v (released cards are kept as where it ran)", run, err)
	}
	if wrote, _ := st.EndAppJobRun("jobrun-000000000001", proto.AppJobFailed, "X", "again"); wrote {
		t.Fatal("an ended run was ended again")
	}
}

// Reports move a run forward only, from its own node; a final one records the
// exit and frees the cards in the same write.
func TestApplyAppJobRunStatusesMovesForwardOnly(t *testing.T) {
	st, a, b, inst := jobsStore(t)
	if _, err := st.CreateAppJobRun(newRun("jobrun-000000000001", inst, a.ID, 0)); err != nil {
		t.Fatal(err)
	}
	report := func(node uint, st0 proto.AppJobRunStatus) {
		t.Helper()
		if err := st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: node, Status: st0}}); err != nil {
			t.Fatal(err)
		}
	}
	get := func() approw.JobRun {
		t.Helper()
		run, err := st.AppJobRunByID("jobrun-000000000001")
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	report(b.ID, proto.AppJobRunStatus{ID: "jobrun-000000000001", State: proto.AppJobRunning})
	if got := get(); got.State != proto.AppJobPending {
		t.Fatalf("another node's report landed: %+v", got)
	}
	report(a.ID, proto.AppJobRunStatus{ID: "jobrun-000000000001", State: proto.AppJobRunning})
	got := get()
	if got.State != proto.AppJobRunning || got.StartedAt == nil {
		t.Fatalf("running = %+v", got)
	}
	report(a.ID, proto.AppJobRunStatus{ID: "jobrun-000000000001", State: proto.AppJobPulling})
	if got := get(); got.State != proto.AppJobRunning {
		t.Fatalf("a late pulling moved the run back: %+v", got)
	}
	code := 3
	report(a.ID, proto.AppJobRunStatus{ID: "jobrun-000000000001", State: proto.AppJobFailed, ExitCode: &code, Code: proto.ErrorAppJobExited, Message: "exited 3"})
	got = get()
	if got.State != proto.AppJobFailed || got.ExitCode == nil || *got.ExitCode != 3 || got.Code != proto.ErrorAppJobExited || got.FinishedAt == nil || len(got.Cards) != 0 {
		t.Fatalf("failed = %+v", got)
	}
	if held, _ := st.JobRunCardsForNode(a.ID); len(held) != 0 {
		t.Fatalf("an ended run still holds %v", held)
	}
	report(a.ID, proto.AppJobRunStatus{ID: "jobrun-000000000001", State: proto.AppJobSucceeded})
	if got := get(); got.State != proto.AppJobFailed {
		t.Fatalf("a final state was left: %+v", got)
	}
}

// A cancel of a run its node has: canceling, and the node's canceled ends
// it; one its node never had ends at once. Either way a cancel is
// idempotent, and only an ended run is deleted.
func TestCancelAndDeleteAppJobRuns(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	for _, id := range []string{"jobrun-000000000001", "jobrun-000000000002"} {
		if _, err := st.CreateAppJobRun(newRun(id, inst, a.ID)); err != nil {
			t.Fatal(err)
		}
	}
	run, changed, err := st.CancelAppJobRun("jobrun-000000000001", false)
	if err != nil || !changed || run.State != proto.AppJobCanceling {
		t.Fatalf("cancel = %+v %v %v", run, changed, err)
	}
	if _, changed, _ := st.CancelAppJobRun("jobrun-000000000001", false); changed {
		t.Fatal("a second cancel changed the run")
	}
	if _, err := st.DeleteAppJobRun("jobrun-000000000001"); !errors.Is(err, approw.ErrJobRunActive) {
		t.Fatalf("delete of a canceling run: %v", err)
	}
	if _, _, err := st.DeleteAppInstanceWithRuns(inst.ID); !errors.Is(err, approw.ErrInstanceHasActiveRuns) {
		t.Fatalf("delete of an instance with active runs: %v", err)
	}
	if err := st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: a.ID, Status: proto.AppJobRunStatus{ID: "jobrun-000000000001", State: proto.AppJobRunning}}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.AppJobRunByID("jobrun-000000000001"); got.State != proto.AppJobCanceling {
		t.Fatalf("running overwrote canceling: %+v", got)
	}
	if run, changed, err := st.CancelAppJobRun("jobrun-000000000002", true); err != nil || !changed || run.State != proto.AppJobCanceled || run.FinishedAt == nil {
		t.Fatalf("immediate cancel = %+v %v %v", run, changed, err)
	}
	if _, changed, _ := st.CancelAppJobRun("jobrun-000000000002", true); changed {
		t.Fatal("canceling an ended run changed it")
	}
	if _, _, err := st.CancelAppJobRun("jobrun-0000000000ff", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel of a missing run: %v", err)
	}
	if _, err := st.DeleteAppJobRun("jobrun-000000000002"); err != nil {
		t.Fatal(err)
	}
	var params int64
	st.db.Model(&AppJobRunParam{}).Where("run_id = ?", "jobrun-000000000002").Count(&params)
	if params != 0 {
		t.Fatal("a deleted run's parameters remain")
	}
	code := 143
	if err := st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: a.ID, Status: proto.AppJobRunStatus{ID: "jobrun-000000000001", State: proto.AppJobCanceled, ExitCode: &code}}}); err != nil {
		t.Fatal(err)
	}
	_, runs, err := st.DeleteAppInstanceWithRuns(inst.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != "jobrun-000000000001" || runs[0].NodeID != a.ID {
		t.Fatalf("delete instance = %+v %v", runs, err)
	}
	var left int64
	st.db.Model(&AppJobRun{}).Count(&left)
	if left != 0 {
		t.Fatalf("%d runs outlived their instance", left)
	}
}

// Creating a run keeps the instance's newest approw.MaxFinishedJobRuns
// finished runs, deleting the older ones with their parameters and cards in
// the same transaction; runs that have not ended are never deleted.
func TestCreateAppJobRunKeepsTheNewestFinishedRuns(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	base := time.Now().UTC().Add(-time.Hour)
	var rows []AppJobRun
	for i := 0; i < approw.MaxFinishedJobRuns+3; i++ {
		finished := base.Add(time.Duration(i) * time.Second)
		rows = append(rows, AppJobRun{ID: fmt.Sprintf("jobrun-%012d", i), InstanceID: inst.ID, App: "burn", Job: "burn",
			State: proto.AppJobSucceeded, NodeID: a.ID, CreatedAt: finished, UpdatedAt: finished, FinishedAt: &finished})
	}
	if err := st.db.CreateInBatches(rows, 100).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.db.Create(&AppJobRunParam{RunID: "jobrun-000000000000", Name: "X", Value: "1"}).Error; err != nil {
		t.Fatal(err)
	}
	created, err := st.CreateAppJobRun(newRun("jobrun-0000000fffff", inst, a.ID, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(created.Pruned) != 3 {
		t.Fatalf("pruned %+v, want the 3 oldest", created.Pruned)
	}
	for i, p := range created.Pruned {
		if want := fmt.Sprintf("jobrun-%012d", 2-i); p.ID != want || p.NodeID != a.ID {
			t.Fatalf("pruned[%d] = %+v, want %s", i, p, want)
		}
	}
	var kept, params int64
	st.db.Model(&AppJobRun{}).Where("instance_id = ?", inst.ID).Count(&kept)
	st.db.Model(&AppJobRunParam{}).Where("run_id = ?", "jobrun-000000000000").Count(&params)
	if kept != approw.MaxFinishedJobRuns+1 || params != 0 {
		t.Fatalf("kept %d runs (want %d) and %d of a pruned run's parameters", kept, approw.MaxFinishedJobRuns+1, params)
	}
	page, err := st.AppJobRunsForInstance(inst.ID, approw.JobRunFilter{}, 2, "")
	if err != nil || len(page) != 2 || page[0].ID != "jobrun-0000000fffff" || page[1].ID != fmt.Sprintf("jobrun-%012d", approw.MaxFinishedJobRuns+2) {
		t.Fatalf("first page = %+v %v", page, err)
	}
	next, err := st.AppJobRunsForInstance(inst.ID, approw.JobRunFilter{}, 2, page[1].ID)
	if err != nil || len(next) != 2 || next[0].ID != fmt.Sprintf("jobrun-%012d", approw.MaxFinishedJobRuns+1) {
		t.Fatalf("second page = %+v %v", next, err)
	}
	if _, err := st.AppJobRunsForInstance("app-0000000000ff", approw.JobRunFilter{}, 2, page[1].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a cursor of another instance: %v", err)
	}
}

// The reads on paths that run per node, per page or per sweep use their
// indexes and sort nothing.
func TestAppJobRunQueriesUseTheirIndexes(t *testing.T) {
	st, _, _, _ := jobsStore(t)
	for name, query := range map[string]string{
		"instance page":   "SELECT * FROM app_job_runs WHERE instance_id = 'app-000000000001' ORDER BY created_at DESC, id DESC LIMIT 50",
		"retention":       "SELECT id, node_id FROM app_job_runs WHERE instance_id = 'app-000000000001' AND finished_at IS NOT NULL ORDER BY created_at DESC, id DESC LIMIT -1 OFFSET 200",
		"node runs":       "SELECT * FROM app_job_runs WHERE node_id = 1 ORDER BY id",
		"active runs":     "SELECT * FROM app_job_runs WHERE state IN ('pending','pulling','running','canceling') ORDER BY id",
		"node held cards": "SELECT run_id, gpu_index FROM app_job_run_cards WHERE node_id = 1 AND held",
		"held cards":      "SELECT run_id, node_id, gpu_index FROM app_job_run_cards WHERE held",
		"run's params":    "SELECT * FROM app_job_run_params WHERE run_id IN ('a','b') ORDER BY run_id, name",
	} {
		plan := explainPlan(t, st, query)
		if strings.Contains(plan, "TEMP B-TREE") && name != "active runs" {
			t.Fatalf("%s sorts: %s", name, plan)
		}
		if !strings.Contains(plan, "INDEX") {
			t.Fatalf("%s uses no index: %s", name, plan)
		}
	}
}

// The reads the node's desired state, the sweep, the ledger and the form
// take: a node's runs (ended ones by row only), the runs that have not ended,
// the held cards of the fleet and the node's cards as a run sees them.
func TestAppJobRunReadsForNodesAndTheFleet(t *testing.T) {
	st, a, b, inst := jobsStore(t)
	for _, in := range []approw.NewJobRun{newRun("jobrun-000000000001", inst, a.ID, 0), newRun("jobrun-000000000002", inst, a.ID, 1), newRun("jobrun-000000000003", inst, b.ID)} {
		if _, err := st.CreateAppJobRun(in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.EndAppJobRun("jobrun-000000000002", proto.AppJobFailed, proto.ErrorAppJobNodeLost, "gone"); err != nil {
		t.Fatal(err)
	}
	runs, err := st.AppJobRunsForNode(a.ID)
	if err != nil || len(runs) != 2 || runs[0].ID != "jobrun-000000000001" || len(runs[0].Params) != 1 || len(runs[0].Cards) != 1 ||
		runs[1].State != proto.AppJobFailed || len(runs[1].Params) != 0 {
		t.Fatalf("node runs = %+v %v", runs, err)
	}
	active, err := st.ActiveAppJobRuns()
	if err != nil || len(active) != 2 || active[0].ID != "jobrun-000000000001" || active[1].ID != "jobrun-000000000003" {
		t.Fatalf("active = %+v %v", active, err)
	}
	fleet, err := st.JobRunCardsByNode()
	if err != nil || len(fleet) != 1 || fleet[a.ID][0] != (CardHolder{Kind: CardHolderJobRun, ID: "jobrun-000000000001"}) || len(fleet[a.ID]) != 1 {
		t.Fatalf("fleet held cards = %v %v", fleet, err)
	}
	cards, err := st.AppJobNodeCards(a.ID)
	if err != nil || len(cards) != 4 || cards[0].Busy != approw.CardBusyJob || cards[1].Busy != "" || cards[0].Name != "H100" || cards[0].MemoryBytes != 80<<30 {
		t.Fatalf("node cards = %+v %v", cards, err)
	}
	if seen, err := st.AppNodeLastSeen(a.ID); err != nil || seen == nil {
		t.Fatalf("a node seen = %v %v", seen, err)
	}
	if _, err := st.AppNodeLastSeen(999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a missing node: %v", err)
	}
	if _, err := st.AppJobRunByID("jobrun-0000000000ff"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a missing run: %v", err)
	}
	if _, err := st.DeleteAppJobRun("jobrun-0000000000ff"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete of a missing run: %v", err)
	}
	if _, err := st.EndAppJobRun("jobrun-000000000001", proto.AppJobRunning, "", ""); err == nil {
		t.Fatal("ended a run in a state that is not final")
	}
}
