package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestAgentMigrationPreservesNativeIdentityAndRollsBack(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE schema_version(version INTEGER PRIMARY KEY)`,
		`CREATE TABLE workspaces(id TEXT PRIMARY KEY,user_id TEXT NOT NULL,deployment_id TEXT NOT NULL,created_at INTEGER NOT NULL,model_snapshot TEXT NOT NULL DEFAULT '')`,
		`INSERT INTO workspaces VALUES('legacy','owner','original-model',123,'')`,
		`CREATE TRIGGER reject_marker BEFORE INSERT ON schema_version WHEN NEW.version=7 BEGIN SELECT RAISE(ABORT,'injected'); END`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &Store{DB: db}
	if err = s.EnsureAgentSchema(ctx); err == nil {
		t.Fatal("injected migration failure ignored")
	}
	if _, err = db.Exec(`SELECT agent_kind FROM workspaces`); err == nil {
		t.Fatal("partial column survived rollback")
	}
	if _, err = db.Exec(`DROP TRIGGER reject_marker`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.EnsureAgentSchema(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.EnsureStorageSchema(ctx); err != nil {
		t.Fatal(err)
	}
	w, err := s.WorkspaceByID(ctx, "legacy")
	if err != nil || w.AgentKind != "openclaw" || w.DeploymentID != "original-model" || w.CreatedAt != 123 {
		t.Fatal("legacy native identity changed", err)
	}
	if err = s.CreateWorkspace(ctx, Workspace{ID: "hermes", UserID: "owner", DeploymentID: "original-model", AgentKind: "hermes", CreatedAt: 456}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"hermes", "openclaw"} {
		w, err = s.RecentAgentWorkspace(ctx, "owner", kind)
		if err != nil || w.AgentKind != kind {
			t.Fatal("default crossed native histories", kind, err)
		}
		candidate := Workspace{ID: "duplicate-" + kind, UserID: "owner", DeploymentID: "original-model", AgentKind: kind}
		got, err := s.EnsureWorkspace(ctx, candidate)
		if err != nil || got.ID != w.ID {
			t.Fatal("entry duplicated workspace", kind, err)
		}
	}
	if err = s.CreateWorkspace(ctx, Workspace{ID: "bad", AgentKind: "unknown"}); err == nil {
		t.Fatal("unsupported Agent persisted")
	}
}
