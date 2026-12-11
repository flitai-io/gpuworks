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

// oldJobRunsDB is a database at the shape migration 320 left, holding two
// runs of before ranks: one ended, one running on two cards.
func oldJobRunsDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := appsDB(t)
	if err := migrateDB(db, []migration{migrationByName(t, "app_job_runs")}); err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	finished := started.Add(time.Minute)
	code := 3
	for _, row := range []appJobRunV260{
		{ID: "jobrun-000000000001", InstanceID: "app-000000000001", App: "burn", Job: "burn", State: proto.AppJobFailed,
			ExitCode: &code, Code: proto.ErrorAppJobExited, Message: "the job exited with code 3", NodeID: 4, GPUCount: 1,
			CreatedAt: started, StartedAt: &started, FinishedAt: &finished, UpdatedAt: finished},
		{ID: "jobrun-000000000002", InstanceID: "app-000000000001", App: "burn", Job: "burn", State: proto.AppJobRunning,
			NodeID: 4, GPUCount: 2, CreatedAt: started, StartedAt: &started, UpdatedAt: started},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, card := range []appJobRunCardV260{
		{RunID: "jobrun-000000000001", GPUIndex: 0, NodeID: 4, Ident: "GPU-0"},
		{RunID: "jobrun-000000000002", GPUIndex: 0, NodeID: 4, Ident: "GPU-0", Held: true},
		{RunID: "jobrun-000000000002", GPUIndex: 1, NodeID: 4, Ident: "GPU-1", Held: true},
	} {
		if err := db.Create(&card).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// Migration 321 gives every run of before ranks one rank 0 on its node with
// its own course, every card rank 0's (held ones still held), and the run a
// master port of 0; it runs again on its own shape without a change.
func TestAppJobRunRanksMigrationMakesEveryOldRunRankZero(t *testing.T) {
	db := oldJobRunsDB(t)
	m := migrationByName(t, "app_job_run_ranks")
	if m.Version != 321 || LatestMigration() < m.Version {
		t.Fatalf("app_job_run_ranks is migration %d, want 321 at or before the head (%d)", m.Version, LatestMigration())
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for table, cols := range map[string][]string{
		"app_job_runs":      {"master_port", "failed_rank"},
		"app_job_run_ranks": {"run_id", "node_rank", "node_id", "state", "exit_code", "code", "message", "started_at", "finished_at", "updated_at"},
		"app_job_run_cards": {"run_id", "node_rank", "gpu_index", "node_id", "ident", "held"},
	} {
		for _, col := range cols {
			if !db.Migrator().HasColumn(table, col) {
				t.Fatalf("%s.%s is missing", table, col)
			}
		}
	}
	if db.Migrator().HasTable("app_job_run_cards_v261") {
		t.Fatal("the rebuilt cards table kept its temporary name")
	}
	for table, index := range map[string]string{
		"app_job_run_cards": "idx_app_job_run_cards_held", "app_job_runs": "idx_app_job_runs_master_port", "app_job_run_ranks": "idx_app_job_run_ranks_node",
	} {
		if !db.Migrator().HasIndex(table, index) {
			t.Fatalf("index %s on %s is missing", index, table)
		}
	}
	var ranks []AppJobRunRank
	if err := db.Order("run_id").Find(&ranks).Error; err != nil {
		t.Fatal(err)
	}
	if len(ranks) != 2 || ranks[0].NodeRank != 0 || ranks[0].NodeID != 4 || ranks[0].State != proto.AppJobFailed ||
		ranks[0].ExitCode == nil || *ranks[0].ExitCode != 3 || ranks[0].Code != proto.ErrorAppJobExited || ranks[0].FinishedAt == nil ||
		ranks[1].State != proto.AppJobRunning || ranks[1].StartedAt == nil || ranks[1].FinishedAt != nil {
		t.Fatalf("ranks = %+v", ranks)
	}
	var cards []AppJobRunCard
	if err := db.Order("run_id, gpu_index").Find(&cards).Error; err != nil {
		t.Fatal(err)
	}
	if len(cards) != 3 || cards[0].Held || !cards[1].Held || !cards[2].Held || cards[2].Ident != "GPU-1" || cards[2].NodeRank != 0 {
		t.Fatalf("cards = %+v", cards)
	}
	// The held index still holds: a card one run holds is no other's.
	if err := db.Table("app_job_run_cards").Create(&appJobRunCardV261{RunID: "jobrun-000000000003", GPUIndex: 1, NodeID: 4, Held: true}).Error; err == nil {
		t.Fatal("a second run held a held card after the rebuild")
	}
	// Two ranks of one run hold cards of the same index on their nodes.
	if err := db.Table("app_job_run_cards").Create(&appJobRunCardV261{RunID: "jobrun-000000000003", NodeRank: 1, GPUIndex: 0, NodeID: 5, Held: true}).Error; err != nil {
		t.Fatalf("rank 1's card 0: %v", err)
	}
	if err := db.Table("app_job_run_cards").Create(&appJobRunCardV261{RunID: "jobrun-000000000003", NodeRank: 0, GPUIndex: 0, NodeID: 6, Held: true}).Error; err != nil {
		t.Fatalf("rank 0's card 0: %v", err)
	}
	var run AppJobRun
	if err := db.Where("id = ?", "jobrun-000000000002").First(&run).Error; err != nil || run.MasterPort != 0 || run.FailedRank != nil {
		t.Fatalf("run = %+v %v", run, err)
	}
	// Again: nothing changes, one marker.
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(db); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	var n, markers int64
	db.Model(&AppJobRunRank{}).Count(&n)
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if n != 2 || markers != 1 {
		t.Fatalf("ranks=%d markers=%d after a second apply", n, markers)
	}
}

// A failure after the change rolls back the schema, the rebuilt table, the
// backfill and the marker together; the database starts again on the old
// shape and the migration then succeeds.
func TestAppJobRunRanksMigrationRollsBackItsStepAndMarker(t *testing.T) {
	db := oldJobRunsDB(t)
	m := migrationByName(t, "app_job_run_ranks")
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
	if db.Migrator().HasTable("app_job_run_ranks") || db.Migrator().HasColumn("app_job_run_cards", "node_rank") ||
		db.Migrator().HasColumn("app_job_runs", "master_port") || db.Migrator().HasTable("app_job_run_cards_v261") {
		t.Fatal("the change survived the rollback")
	}
	var markers, cards int64
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	db.Table("app_job_run_cards").Count(&cards)
	if markers != 0 || cards != 3 {
		t.Fatalf("markers=%d cards=%d after the rollback", markers, cards)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("the retried migration failed: %v", err)
	}
	var ranks int64
	db.Model(&AppJobRunRank{}).Count(&ranks)
	if ranks != 2 {
		t.Fatalf("%d ranks after the retry, want 2", ranks)
	}
}

// ranksStore is jobsStore with cards 0-3 on node b too.
func ranksStore(t *testing.T) (*Store, *Node, *Node, approw.Instance) {
	t.Helper()
	st, a, b, inst := jobsStore(t)
	for i := 0; i < 4; i++ {
		card := GPU{NodeID: b.ID, Index: i, Ident: fmt.Sprintf("GPU-b%d", i), Name: "H100", MemoryTotal: 80 << 30}
		if err := st.db.Create(&card).Error; err != nil {
			t.Fatal(err)
		}
	}
	return st, a, b, inst
}

// newRankedRun is a run over a and b, one card each: cardA on a, cardB on b.
func newRankedRun(id string, inst approw.Instance, a, b uint, port, cardA, cardB int) approw.NewJobRun {
	in := newRun(id, inst, a, cardA)
	in.MasterPort = port
	in.Ranks = []approw.NewJobRank{{NodeID: a, Cards: []approw.JobCard{{Index: cardA}}}, {NodeID: b, Cards: []approw.JobCard{{Index: cardB}}}}
	return in
}

// A run over two nodes claims every rank's cards or none: rank 1's card
// busy leaves rank 0's idle card unclaimed and stores nothing; a master
// port of a node is one unended run's at a time.
func TestARunOverTwoNodesClaimsAllItsCardsOrNone(t *testing.T) {
	st, a, b, inst := ranksStore(t)
	busy := Instance{TenantID: DefaultTenantID, UUID: "i-busy", NodeID: b.ID, State: proto.InstRunning, GPUIndexes: "[1]"}
	if err := st.db.Create(&busy).Error; err != nil {
		t.Fatal(err)
	}
	_, err := st.CreateAppJobRun(newRankedRun("jobrun-000000000001", inst, a.ID, b.ID, 28300, 0, 1))
	var claim *approw.CardClaimError
	if !errors.As(err, &claim) || claim.Rank != 1 || claim.NodeID != b.ID || claim.Index != 1 || claim.Reason != approw.CardBusyInstance {
		t.Fatalf("rank 1's busy card: %v %+v", err, claim)
	}
	var runs, ranks, cards int64
	st.db.Model(&AppJobRun{}).Count(&runs)
	st.db.Model(&AppJobRunRank{}).Count(&ranks)
	st.db.Model(&AppJobRunCard{}).Count(&cards)
	if runs+ranks+cards != 0 {
		t.Fatalf("a refused run left runs=%d ranks=%d cards=%d", runs, ranks, cards)
	}
	created, err := st.CreateAppJobRun(newRankedRun("jobrun-000000000002", inst, a.ID, b.ID, 28300, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	run := created.Run
	if len(run.Ranks) != 2 || run.Ranks[1].NodeID != b.ID || run.Ranks[1].Cards[0].Ident != "GPU-b0" || run.NodeID != a.ID ||
		run.MasterPort != 28300 || run.Cards[0].Ident != "GPU-a0" || run.Ranks[0].State != proto.AppJobPending {
		t.Fatalf("created = %+v", run)
	}
	if _, err := st.CreateAppJobRun(newRankedRun("jobrun-000000000003", inst, a.ID, b.ID, 28300, 2, 2)); !errors.Is(err, approw.ErrMasterPortTaken) {
		t.Fatalf("a held master port: %v", err)
	}
	// The database refuses it too, whatever the code above does.
	if err := st.db.Create(&AppJobRun{ID: "jobrun-000000000004", InstanceID: inst.ID, App: "burn", Job: "burn", State: proto.AppJobPending, NodeID: a.ID, MasterPort: 28300}).Error; err == nil {
		t.Fatal("a second unended run held the master port")
	}
	ports, _ := st.AppJobMasterPorts(a.ID)
	if len(ports) != 1 || !ports[28300] {
		t.Fatalf("ports = %v", ports)
	}
	if runs, _ := st.AppJobRunsForNode(b.ID); len(runs) != 1 || runs[0].ID != run.ID || len(runs[0].Ranks) != 2 {
		t.Fatalf("node b's runs = %+v", runs)
	}
	// Its end lets every rank's cards and the port go.
	if _, err := st.EndAppJobRun(run.ID, proto.AppJobFailed, proto.ErrorAppJobContentChanged, "changed"); err != nil {
		t.Fatal(err)
	}
	for _, node := range []uint{a.ID, b.ID} {
		if held, _ := st.JobRunCardsForNode(node); len(held) != 0 {
			t.Fatalf("node %d still holds %v", node, held)
		}
	}
	if ports, _ := st.AppJobMasterPorts(a.ID); len(ports) != 0 {
		t.Fatalf("the ended run's port is held: %v", ports)
	}
	ended, _ := st.AppJobRunByID(run.ID)
	if ended.State != proto.AppJobFailed || ended.FailedRank == nil || *ended.FailedRank != 0 || ended.Code != proto.ErrorAppJobContentChanged ||
		ended.Ranks[1].State != proto.AppJobFailed {
		t.Fatalf("ended = %+v", ended)
	}
	if _, err := st.CreateAppJobRun(newRankedRun("jobrun-000000000005", inst, a.ID, b.ID, 28300, 0, 0)); err != nil {
		t.Fatalf("the port and cards of an ended run: %v", err)
	}
}

// Runs over two nodes racing for one card of node b: exactly one commits,
// and the losers claim nothing on node a either.
func TestConcurrentRunsOverTwoNodesHaveOneWinner(t *testing.T) {
	st, a, b, inst := ranksStore(t)
	const racers = 4
	var wg sync.WaitGroup
	errs := make([]error, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = st.CreateAppJobRun(newRankedRun(fmt.Sprintf("jobrun-0000000002%02d", i), inst, a.ID, b.ID, 28300+i, i, 3))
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
	held, _ := st.JobRunCardsForNode(a.ID)
	if won != 1 || len(held) != 1 {
		t.Fatalf("won=%d node a holds %v", won, held)
	}
}

// A rank's report lands only on its own rank; the run follows: canceling
// when a rank fails while another runs, failed naming that rank once all
// have ended; a report of a node without a rank of the run changes nothing.
func TestRankReportsSettleTheRun(t *testing.T) {
	st, a, b, inst := ranksStore(t)
	created, err := st.CreateAppJobRun(newRankedRun("jobrun-000000000001", inst, a.ID, b.ID, 28300, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Run.ID
	report := func(node uint, state string, exit *int, code string) {
		t.Helper()
		if err := st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: node, Status: proto.AppJobRunStatus{ID: id, State: state, ExitCode: exit, Code: code}}}); err != nil {
			t.Fatal(err)
		}
	}
	report(a.ID, proto.AppJobReady, nil, "")
	report(b.ID, proto.AppJobRunning, nil, "")
	report(a.ID, proto.AppJobPulling, nil, "") // backwards: ignored
	run, _ := st.AppJobRunByID(id)
	if run.State != proto.AppJobPulling || run.Ranks[0].State != proto.AppJobReady || run.Ranks[1].State != proto.AppJobRunning || run.StartedAt != nil {
		t.Fatalf("run = %+v", run)
	}
	report(999, proto.AppJobFailed, nil, "BOGUS")
	one := 1
	report(b.ID, proto.AppJobFailed, &one, proto.ErrorAppJobExited)
	run, _ = st.AppJobRunByID(id)
	if run.State != proto.AppJobCanceling || run.FailedRank == nil || *run.FailedRank != 1 || run.Code != proto.ErrorAppJobExited || run.FinishedAt != nil {
		t.Fatalf("after rank 1 failed = %+v", run)
	}
	if held, _ := st.JobRunCardsForNode(b.ID); len(held) != 1 {
		t.Fatalf("cards went before the run ended: %v", held)
	}
	report(a.ID, proto.AppJobCanceled, nil, "")
	run, _ = st.AppJobRunByID(id)
	if run.State != proto.AppJobFailed || *run.FailedRank != 1 || *run.ExitCode != 1 || run.FinishedAt == nil {
		t.Fatalf("ended = %+v", run)
	}
	if held, _ := st.JobRunCardsForNode(b.ID); len(held) != 0 {
		t.Fatalf("cards after the end: %v", held)
	}
	// A late report changes nothing.
	report(a.ID, proto.AppJobRunning, nil, "")
	if again, _ := st.AppJobRunByID(id); again.State != proto.AppJobFailed || again.Ranks[0].State != proto.AppJobCanceled {
		t.Fatalf("after a late report = %+v", again)
	}
	// A server-decided end of one rank, on another run.
	second, err := st.CreateAppJobRun(newRankedRun("jobrun-000000000002", inst, a.ID, b.ID, 28301, 1, 1))
	if err != nil {
		t.Fatal(err)
	}
	if wrote, err := st.EndAppJobRunRank(second.Run.ID, 1, proto.AppJobFailed, proto.ErrorAppJobNodeLost, "lost"); err != nil || !wrote {
		t.Fatalf("end rank 1: %v %v", wrote, err)
	}
	if wrote, _ := st.EndAppJobRunRank(second.Run.ID, 1, proto.AppJobFailed, proto.ErrorAppJobNodeLost, "lost"); wrote {
		t.Fatal("an ended rank was ended again")
	}
	if _, err := st.EndAppJobRunRank(second.Run.ID, 0, proto.AppJobRunning, "", ""); err == nil {
		t.Fatal("a rank was ended in a state that is not final")
	}
	if run, _ := st.AppJobRunByID(second.Run.ID); run.State != proto.AppJobCanceling || *run.FailedRank != 1 {
		t.Fatalf("after rank 1 was lost = %+v", run)
	}
	// Delete returns every rank's node.
	if _, err := st.EndAppJobRunRank(second.Run.ID, 0, proto.AppJobCanceled, "", ""); err != nil {
		t.Fatal(err)
	}
	deleted, err := st.DeleteAppJobRun(second.Run.ID)
	if err != nil || len(deleted.NodeIDs()) != 2 || deleted.NodeIDs()[1] != b.ID {
		t.Fatalf("deleted = %+v %v", deleted, err)
	}
	var left int64
	st.db.Model(&AppJobRunRank{}).Where("run_id = ?", second.Run.ID).Count(&left)
	if left != 0 {
		t.Fatalf("%d ranks left after the delete", left)
	}
}

// The reads that run per node and per sweep over ranks use their indexes
// and sort nothing.
func TestAppJobRunRankQueriesUseTheirIndexes(t *testing.T) {
	st, _, _, _ := jobsStore(t)
	for name, query := range map[string]string{
		"node's ranks":        "SELECT run_id FROM app_job_run_ranks WHERE node_id = 1 ORDER BY run_id",
		"runs by id":          "SELECT * FROM app_job_runs WHERE id IN ('a','b') ORDER BY id",
		"runs' ranks":         "SELECT * FROM app_job_run_ranks WHERE run_id IN ('a','b') ORDER BY run_id, node_rank",
		"runs' cards":         "SELECT * FROM app_job_run_cards WHERE run_id IN ('a','b') ORDER BY run_id, node_rank, gpu_index",
		"node's master ports": "SELECT master_port FROM app_job_runs WHERE node_id = 1 AND master_port > 0 AND finished_at IS NULL",
		"rank of a node":      "SELECT * FROM app_job_run_ranks WHERE run_id = 'a' AND node_id = 1 LIMIT 1",
	} {
		plan := explainPlan(t, st, query)
		if strings.Contains(plan, "TEMP B-TREE") {
			t.Fatalf("%s sorts: %s", name, plan)
		}
		if !strings.Contains(plan, "INDEX") {
			t.Fatalf("%s uses no index: %s", name, plan)
		}
	}
}
