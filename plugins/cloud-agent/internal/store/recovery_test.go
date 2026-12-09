package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestRecoverySchemaRollsBackColumnAndMarkerTogether(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, query := range []string{`CREATE TABLE tasks(id TEXT PRIMARY KEY)`, `CREATE TABLE schema_version(version INTEGER PRIMARY KEY)`, `CREATE TRIGGER reject_recovery_marker BEFORE INSERT ON schema_version WHEN NEW.version=4 BEGIN SELECT RAISE(ABORT,'injected migration failure'); END`} {
		if _, err = db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	s := &Store{DB: db}
	if err = s.EnsureRecoverySchema(context.Background()); err == nil {
		t.Fatal("migration unexpectedly succeeded")
	}
	var count int
	if err = db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('tasks') WHERE name='gateway_run_id'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("column survived failed marker transaction")
	}
	if _, err = db.Exec(`DROP TRIGGER reject_recovery_marker`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err = s.EnsureRecoverySchema(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM schema_version WHERE version=4`).Scan(&count); err != nil || count != 1 {
		t.Fatal("schema marker not idempotent", err, count)
	}
}
func TestRecoveryRunIdentityAndTerminalCompareAndSwap(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if err = s.EnsureRecoverySchema(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateUser(ctx, User{ID: "owner", Email: "owner@test", PasswordHash: []byte("hash")}); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateWorkspace(ctx, Workspace{ID: "workspace", UserID: "owner", DeploymentID: "deployment"}); err != nil {
		t.Fatal(err)
	}
	if err = s.StartTask(ctx, Task{ID: "task", WorkspaceID: "workspace", State: "running"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err = s.RecordGatewayRun(ctx, "task", "resp_same"); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.RecordGatewayRun(ctx, "task", "resp_other"); err == nil {
		t.Fatal("overwrote run identity")
	}
	tasks, err := s.RecoveryTasks(ctx, "workspace")
	if err != nil || len(tasks) != 1 || tasks[0].GatewayRunID != "resp_same" {
		t.Fatal("recovery facts missing", err)
	}
	if changed, err := s.FinishRecoveredTask(ctx, "task", "resp_other", "completed", ""); err != nil || changed {
		t.Fatal("settled another run", err)
	}
	if changed, err := s.FinishRecoveredTask(ctx, "task", "resp_same", "completed", "confirmed"); err != nil || !changed {
		t.Fatal("did not settle confirmed run", err)
	}
	if changed, err := s.FinishRecoveredTask(ctx, "task", "resp_same", "failed", "late"); err != nil || changed {
		t.Fatal("overwrote terminal outcome", err)
	}
	if active, err := s.ActiveTasks(ctx, "workspace"); err != nil || active {
		t.Fatal("confirmed task still prevents idle", err)
	}
}
