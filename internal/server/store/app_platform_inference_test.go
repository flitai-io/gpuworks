package store

import (
	"errors"
	"strings"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/bus"
)

// Migration 331 records on deployments and benchmark runs the app instance
// that created them (and on deployments the account): every existing row
// was created by no app; a failure rolls back the columns and the marker;
// it runs again unchanged.
func TestAppPlatformInferenceMigration(t *testing.T) {
	db := appsDB(t)
	for _, stmt := range []string{
		`CREATE TABLE deployments (id integer PRIMARY KEY, name text, desired_state text, created_at datetime, updated_at datetime)`,
		`CREATE TABLE benchmark_runs (id integer PRIMARY KEY, name text, state text, created_by integer, created_at datetime, updated_at datetime)`,
		`INSERT INTO deployments (id, name, desired_state) VALUES (1, 'qwen', 'active')`,
		`INSERT INTO benchmark_runs (id, name, state, created_by) VALUES (1, 'perf', 'done', 0)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	m := migrationByName(t, "app_platform_inference")
	if m.Version != 331 {
		t.Fatalf("app_platform_inference is migration %d", m.Version)
	}
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected")
	}
	if err := migrateDB(db, []migration{failing}); err == nil || db.Migrator().HasColumn("deployments", "app_instance_id") ||
		db.Migrator().HasColumn("benchmark_runs", "app_instance_id") {
		t.Fatalf("rollback: %v", err)
	}
	var markers int64
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 0 {
		t.Fatal("the failed migration left its marker")
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	var dep struct{ AppInstanceID string }
	if err := db.Raw(`SELECT app_instance_id FROM deployments WHERE id = 1`).Scan(&dep).Error; err != nil || dep.AppInstanceID != "" {
		t.Fatalf("old deployment = %+v %v", dep, err)
	}
	var run struct{ AppInstanceID string }
	if err := db.Raw(`SELECT app_instance_id FROM benchmark_runs WHERE id = 1`).Scan(&run).Error; err != nil || run.AppInstanceID != "" {
		t.Fatalf("old run = %+v %v", run, err)
	}
	for table, index := range map[string]string{"deployments": "idx_deployments_app_instance_id", "benchmark_runs": "idx_benchmark_runs_app_instance_id"} {
		if !db.Migrator().HasIndex(table, index) {
			t.Fatalf("%s is missing", index)
		}
	}
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 1 {
		t.Fatal("the marker is missing")
	}
	if err := m.Apply(db); err != nil {
		t.Fatalf("second apply: %v", err)
	}
}

// An instance's deployments and benchmark runs are read through the
// app_instance_id index, newest first, and counted without the ones being
// deleted or ended.
func TestAppPlatformInferenceReads(t *testing.T) {
	st, err := Open("file:app_platform_inference_reads?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const inst = "app-0123456789ab"
	var ids []uint
	for i, state := range []DeploymentState{DeployActive, DeployStopped, DeployDeleting} {
		d, err := st.CreateDeployment(&Deployment{TenantID: DefaultTenantID, Name: string(rune('a' + i)), ServedName: string(rune('a' + i)), State: state, AppInstanceID: inst})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	if _, err := st.CreateDeployment(&Deployment{TenantID: DefaultTenantID, Name: "console", ServedName: "console", State: DeployActive}); err != nil {
		t.Fatal(err)
	}
	got, err := st.AppInstanceDeploymentIDs(inst, 2)
	if err != nil || len(got) != 2 || got[0] != ids[2] || got[1] != ids[1] {
		t.Fatalf("ids = %v %v", got, err)
	}
	if n, err := st.CountAppInstanceDeployments(inst); err != nil || n != 2 {
		t.Fatalf("count = %d %v", n, err)
	}
	for _, state := range []string{"running", "done", "failed", "canceled", "pending"} {
		if _, err := st.InTenant(DefaultTenantID).CreateBenchmarkRun(&BenchmarkRun{TenantID: DefaultTenantID, Name: state, State: state, AppInstanceID: inst}, BenchmarkConflictStart); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := st.CountAppInstanceActiveBenchmarks(inst); err != nil || n != 2 {
		t.Fatalf("active = %d %v", n, err)
	}
	if runs, err := st.AppInstanceBenchmarkIDs(inst, 10); err != nil || len(runs) != 5 || runs[0] < runs[4] {
		t.Fatalf("runs = %v %v", runs, err)
	}
	for _, q := range []string{
		`SELECT id FROM deployments WHERE app_instance_id = 'x' ORDER BY id DESC LIMIT 2`,
		`SELECT id FROM benchmark_runs WHERE app_instance_id = 'x' ORDER BY id DESC LIMIT 2`,
	} {
		var steps []struct {
			Detail string `gorm:"column:detail"`
		}
		if err := st.db.Raw("EXPLAIN QUERY PLAN " + q).Scan(&steps).Error; err != nil {
			t.Fatal(err)
		}
		used := false
		for _, s := range steps {
			used = used || (len(s.Detail) > 0 && (strings.Contains(s.Detail, "idx_deployments_app_instance_id") || strings.Contains(s.Detail, "idx_benchmark_runs_app_instance_id")))
		}
		if !used {
			t.Fatalf("%s: %+v", q, steps)
		}
	}
}
