package store

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// ---- migration 324 ----

// tcIndexColumns is the columns of an index, in order.
func tcIndexColumns(t *testing.T, db *gorm.DB, index string) []string {
	t.Helper()
	var rows []struct {
		Seqno int
		Name  string
	}
	if err := db.Raw("PRAGMA index_info(" + index + ")").Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(rows))
	for _, r := range rows {
		out[r.Seqno] = r.Name
	}
	return out
}

var tcTaskIndexes = []struct {
	table, index string
	columns      []string
}{
	{"app_job_runs", "idx_app_job_runs_created", []string{"created_at", "id"}},
	{"benchmark_runs", "idx_benchmark_runs_created", []string{"created_at", "id"}},
	{"network_test_runs", "idx_network_test_runs_started", []string{"started_at", "id"}},
	{"model_files", "idx_model_files_state_updated", []string{"state", "updated_at", "id"}},
	{"image_nodes", "idx_image_nodes_state_updated", []string{"state", "updated_at", "id"}},
}

// tcPreTaskCenterDB is a database with the five tables the indexes go on
// and nothing else of the migration.
func tcPreTaskCenterDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := appsDB(t)
	if err := db.AutoMigrate(&AppJobRun{}, &BenchmarkRun{}, &NetworkTestRun{}, &ModelFile{}, &ImageNode{}); err != nil {
		t.Fatal(err)
	}
	for _, ix := range tcTaskIndexes {
		if cols := tcIndexColumns(t, db, ix.index); len(cols) != 0 {
			t.Fatalf("%s exists before the migration: %v", ix.index, cols)
		}
	}
	return db
}

func tcMarkers(t *testing.T, db *gorm.DB, version int) (n int64) {
	t.Helper()
	if err := db.Model(&SchemaMigration{}).Where("version = ?", version).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMigration263AddsTheTaskCenterIndexes(t *testing.T) {
	m := migrationByName(t, "task_center_indexes")
	if m.Version != 324 || LatestMigration() < m.Version {
		t.Fatalf("task_center_indexes is migration %d, want 324 at or before the head (%d)", m.Version, LatestMigration())
	}
	db := tcPreTaskCenterDB(t)
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for _, ix := range tcTaskIndexes {
		if got := tcIndexColumns(t, db, ix.index); !reflect.DeepEqual(got, ix.columns) {
			t.Errorf("%s on %s = %v, want %v", ix.index, ix.table, got, ix.columns)
		}
		var onTable string
		if err := db.Raw("SELECT tbl_name FROM sqlite_master WHERE type = 'index' AND name = ?", ix.index).Scan(&onTable).Error; err != nil || onTable != ix.table {
			t.Errorf("%s is on %q (%v), want %s", ix.index, onTable, err, ix.table)
		}
	}
	if n := tcMarkers(t, db, 324); n != 1 {
		t.Fatalf("markers = %d", n)
	}
	var marker SchemaMigration
	if err := db.Where("version = ?", 324).First(&marker).Error; err != nil || marker.Name != "task_center_indexes" {
		t.Fatalf("marker = %+v %v", marker, err)
	}
}

// Running it again changes nothing, whether through the runner (which sees
// the marker) or by applying the step itself.
func TestMigration263IsIdempotent(t *testing.T) {
	m := migrationByName(t, "task_center_indexes")
	db := tcPreTaskCenterDB(t)
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	var before []string
	if err := db.Raw("SELECT COALESCE(sql, name) FROM sqlite_master WHERE type = 'index' ORDER BY name").Scan(&before).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if err := m.Apply(db); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	var after []string
	if err := db.Raw("SELECT COALESCE(sql, name) FROM sqlite_master WHERE type = 'index' ORDER BY name").Scan(&after).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Errorf("the schema changed on a repeat:\n%v\n%v", before, after)
	}
	if n := tcMarkers(t, db, 324); n != 1 {
		t.Errorf("markers = %d, want 1", n)
	}
}

// A table that does not exist yet is skipped (a later migration creates
// it): the others get theirs, the marker is written, and nothing makes the
// missing table.
func TestMigration263SkipsTablesThatAreNotThere(t *testing.T) {
	m := migrationByName(t, "task_center_indexes")
	db := appsDB(t)
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("no tables: %v", err)
	}
	for _, ix := range tcTaskIndexes {
		if db.Migrator().HasTable(ix.table) {
			t.Errorf("the migration made %s", ix.table)
		}
	}
	if n := tcMarkers(t, db, 324); n != 1 {
		t.Errorf("markers = %d", n)
	}

	partial := appsDB(t)
	if err := partial.Exec("DELETE FROM schema_migrations").Error; err != nil {
		t.Fatal(err)
	}
	if err := partial.AutoMigrate(&ModelFile{}); err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(partial, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if got := tcIndexColumns(t, partial, "idx_model_files_state_updated"); !reflect.DeepEqual(got, []string{"state", "updated_at", "id"}) {
		t.Errorf("the table that was there has %v", got)
	}
	if got := tcIndexColumns(t, partial, "idx_image_nodes_state_updated"); len(got) != 0 {
		t.Errorf("an index of a table that is not there: %v", got)
	}
}

// A failure after the schema change takes the indexes and the marker with it
// (one transaction); the retry builds them.
func TestMigration263RollsBackItsIndexesAndMarker(t *testing.T) {
	m := migrationByName(t, "task_center_indexes")
	db := tcPreTaskCenterDB(t)
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return fmt.Errorf("injected failure after the indexes")
	}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("the injected failure did not fail the migration")
	}
	for _, ix := range tcTaskIndexes {
		if got := tcIndexColumns(t, db, ix.index); len(got) != 0 {
			t.Errorf("%s survived the rollback: %v", ix.index, got)
		}
	}
	if n := tcMarkers(t, db, 324); n != 0 {
		t.Fatalf("markers = %d, want 0", n)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	for _, ix := range tcTaskIndexes {
		if got := tcIndexColumns(t, db, ix.index); !reflect.DeepEqual(got, ix.columns) {
			t.Errorf("after the retry %s = %v", ix.index, got)
		}
	}
}

// A store opened fresh has the indexes (the whole chain of migrations ran).
func TestOpenedStoreHasTheTaskCenterIndexes(t *testing.T) {
	st := newTestStore(t)
	for _, ix := range tcTaskIndexes {
		if got := tcIndexColumns(t, st.DB(), ix.index); !reflect.DeepEqual(got, ix.columns) {
			t.Errorf("%s = %v, want %v", ix.index, got, ix.columns)
		}
	}
}

// ---- reads ----

// AppInstanceNames: one read by primary key, an unknown ID absent.
func TestAppInstanceNamesByID(t *testing.T) {
	r := newTCRuns(t)
	got, err := r.st.AppInstanceNames([]string{r.one.ID, r.two.ID, "app-0000000000ff", r.one.ID})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{r.one.ID: r.one.Name, r.two.ID: r.two.Name}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}
	if got, err := r.st.AppInstanceNames(nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no ids = %v %v, want an empty map", got, err)
	}
	if got, err := r.st.AppInstanceNames([]string{"app-0000000000ff"}); err != nil || len(got) != 0 {
		t.Errorf("unknown id = %v %v", got, err)
	}
	statements := tcCapture(t, r.st)
	if _, err := r.st.AppInstanceNames([]string{r.one.ID, r.two.ID}); err != nil {
		t.Fatal(err)
	}
	all := statements()
	if len(all) != 1 {
		t.Fatalf("%d statements, want one read", len(all))
	}
	plan := tcPlan(t, r.st, all[0])
	tcCheckPlan(t, all[0], plan, false)
	if !strings.Contains(strings.Join(plan, "|"), "SEARCH app_instances") {
		t.Errorf("not a primary key search: %v", plan)
	}
}

// NodeInferenceOccupants: the node's instances in ID order with their
// deployments' names, cards and port; another node's are not listed.
func TestNodeInferenceOccupantsNameTheirDeployments(t *testing.T) {
	st := newTestStore(t)
	base := tcBase()
	chat := &Deployment{TenantID: DefaultTenantID, Name: "qwen-chat"}
	embed := &Deployment{TenantID: DefaultTenantID, Name: "bge-embed"}
	tcCreate(t, st, chat)
	tcCreate(t, st, embed)
	for _, in := range []Instance{
		{TenantID: DefaultTenantID, UUID: "inst-1111-aaaa", DeploymentID: chat.ID, NodeID: 7, State: proto.InstRunning, GPUIndexes: "[0,1]", APIPort: 30001, CreatedAt: base.Add(-time.Hour)},
		{TenantID: DefaultTenantID, UUID: "inst-2222-bbbb", DeploymentID: embed.ID, NodeID: 7, State: proto.InstStarting, GPUIndexes: "[2]", CreatedAt: base.Add(-time.Minute)},
		{TenantID: DefaultTenantID, UUID: "inst-3333-cccc", DeploymentID: 999, NodeID: 7, State: proto.InstStopped, GPUIndexes: "not json"},
		{TenantID: DefaultTenantID, UUID: "inst-4444-dddd", DeploymentID: chat.ID, NodeID: 8, State: proto.InstRunning, GPUIndexes: "[0]"},
	} {
		tcCreate(t, st, &in)
	}
	got, err := st.NodeInferenceOccupantsAcrossTenants(7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("occupants = %+v", got)
	}
	first := got[0]
	if first.UUID != "inst-1111-aaaa" || first.Deployment != "qwen-chat" || first.DeploymentID != chat.ID || first.State != proto.InstRunning ||
		!reflect.DeepEqual(first.GPUIndexes, []int{0, 1}) || first.Port != 30001 || first.StartedAt == nil || !first.StartedAt.Equal(base.Add(-time.Hour)) ||
		first.StartedAt.Location() != time.UTC {
		t.Errorf("first = %+v", first)
	}
	if got[1].Deployment != "bge-embed" || !reflect.DeepEqual(got[1].GPUIndexes, []int{2}) || got[1].Port != 0 {
		t.Errorf("second = %+v", got[1])
	}
	if got[2].Deployment != "" || len(got[2].GPUIndexes) != 0 || got[2].State != proto.InstStopped {
		t.Errorf("a deployment that is gone and cards that do not parse = %+v", got[2])
	}
	if other, err := st.NodeInferenceOccupantsAcrossTenants(8); err != nil || len(other) != 1 || other[0].UUID != "inst-4444-dddd" {
		t.Errorf("node 8 = %+v %v", other, err)
	}
	if none, err := st.NodeInferenceOccupantsAcrossTenants(99); err != nil || len(none) != 0 || none == nil {
		t.Errorf("a node without instances = %v %v", none, err)
	}
}

// AgentUpgradeItemPhaseCounts: one grouped read of the items' phases per run.
func TestAgentUpgradeItemPhaseCountsGroupByRunAndPhase(t *testing.T) {
	st := newTestStore(t)
	for _, run := range []AgentUpgradeRun{{ID: 1, TargetVersion: "v2", IdempotencyKey: "k1"}, {ID: 2, TargetVersion: "v2", IdempotencyKey: "k2"}, {ID: 3, TargetVersion: "v2", IdempotencyKey: "k3"}} {
		tcCreate(t, st, &run)
	}
	n := 0
	item := func(run uint, phase string) {
		n++
		tcCreate(t, st, &AgentUpgradeItem{RunID: run, NodeUUID: fmt.Sprintf("n%d", n), Phase: phase})
	}
	for _, p := range []string{"queued", "queued", "queued", "succeeded", "failed", "draining"} {
		item(1, p)
	}
	for _, p := range []string{"succeeded", "succeeded"} {
		item(2, p)
	}
	item(4, "queued")
	got, err := st.AgentUpgradeItemPhaseCounts([]uint{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint]map[string]int{1: {"queued": 3, "succeeded": 1, "failed": 1, "draining": 1}, 2: {"succeeded": 2}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("counts = %v, want %v", got, want)
	}
	if got, err := st.AgentUpgradeItemPhaseCounts(nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no runs = %v %v", got, err)
	}
	if got, err := st.AgentUpgradeItemPhaseCounts([]uint{4}); err != nil || len(got) != 1 || got[4]["queued"] != 1 {
		t.Errorf("run 4 = %v %v", got, err)
	}
	statements := tcCapture(t, st)
	if _, err := st.AgentUpgradeItemPhaseCounts([]uint{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	all := statements()
	if len(all) != 1 {
		t.Fatalf("%d statements, want one grouped read", len(all))
	}
	plan := tcPlan(t, st, all[0])
	// It groups the items of the asked runs, found by an index on run_id (the
	// doc comment names idx_agent_upgrade_member; the planner picks the
	// narrower run_id index); the grouping itself sorts those rows.
	tcCheckPlan(t, all[0], plan, true)
	if !strings.Contains(strings.Join(plan, "|"), "SEARCH agent_upgrade_items USING INDEX") {
		t.Errorf("the grouped read does not search an index of the items: %v", plan)
	}
}

// UsernamesByID: the tenant's accounts by primary key; another tenant's ID
// and an unknown one are absent.
func TestUsernamesByIDStaysInItsTenant(t *testing.T) {
	st := openUserIdentitiesStore(t)
	first := st.InTenant(DefaultTenantID)
	second := secondTenant(t, st)
	alice, _, err := first.CreateExternalUser("alice", "acme", "corp:1")
	if err != nil {
		t.Fatal(err)
	}
	bob, _, err := first.CreateExternalUser("bob", "acme", "corp:2")
	if err != nil {
		t.Fatal(err)
	}
	carol, _, err := second.CreateExternalUser("carol", "acme", "corp:3")
	if err != nil {
		t.Fatal(err)
	}
	got, err := first.UsernamesByID([]uint{alice.ID, bob.ID, carol.ID, 9999, alice.ID})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[uint]string{alice.ID: "alice", bob.ID: "bob"}; !reflect.DeepEqual(got, want) {
		t.Errorf("default tenant = %v, want %v", got, want)
	}
	if got, err := second.UsernamesByID([]uint{alice.ID, bob.ID, carol.ID}); err != nil || !reflect.DeepEqual(got, map[uint]string{carol.ID: "carol"}) {
		t.Errorf("second tenant = %v %v", got, err)
	}
	if got, err := first.UsernamesByID(nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no ids = %v %v", got, err)
	}
	if got, err := first.UsernamesByID([]uint{carol.ID}); err != nil || len(got) != 0 {
		t.Errorf("another tenant's id = %v %v", got, err)
	}
	statements := tcCapture(t, st)
	if _, err := first.UsernamesByID([]uint{alice.ID, bob.ID}); err != nil {
		t.Fatal(err)
	}
	all := statements()
	if len(all) != 1 {
		t.Fatalf("%d statements, want one read", len(all))
	}
	plan := tcPlan(t, st, all[0])
	tcCheckPlan(t, all[0], plan, false)
	if !strings.Contains(strings.Join(plan, "|"), "SEARCH users") {
		t.Errorf("not a primary key search: %v", plan)
	}
}
