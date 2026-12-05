package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestStorageMigrationPreservesOldHermesPVCAndLease(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	s := &Store{DB: db}
	for _, migrate := range []func(context.Context) error{s.migrate, s.EnsureRunSchema, s.EnsureAttachmentSchema, s.EnsureAgentSchema} {
		if err = migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.CreateUser(ctx, User{ID: "owner", Email: "storage@test", PasswordHash: []byte("hash")}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO workspaces(id,user_id,deployment_id,created_at,model_snapshot,agent_kind) VALUES('legacy','owner','model',1,'{}','hermes')`); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveLease(ctx, Lease{WorkspaceID: "legacy", SandboxID: "old-sandbox", OperationID: "old-op", State: "stopped"}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TRIGGER reject_storage_marker BEFORE INSERT ON schema_version WHEN NEW.version=8 BEGIN SELECT RAISE(ABORT,'injected'); END`); err != nil {
		t.Fatal(err)
	}
	if err = s.EnsureStorageSchema(ctx); err == nil {
		t.Fatal("injected storage migration failure was ignored")
	}
	if _, err = db.Exec(`SELECT storage_kind FROM workspaces`); err == nil {
		t.Fatal("failed migration retained partial storage column")
	}
	if _, err = db.Exec(`DROP TRIGGER reject_storage_marker`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.EnsureStorageSchema(ctx); err != nil {
			t.Fatal(err)
		}
	}
	w, err := s.WorkspaceByID(ctx, "legacy")
	if err != nil || w.StorageKind != StoragePVC || w.AgentKind != "hermes" {
		t.Fatal("legacy storage changed", err)
	}
	lease, err := s.Lease(ctx, w.ID)
	if err != nil || lease.SandboxID != "old-sandbox" || lease.OperationID != "old-op" {
		t.Fatal("migration lost lease identity", err)
	}
	if _, err = db.Exec(`UPDATE workspaces SET storage_kind='cube-rootfs-pause-v1' WHERE id='legacy'`); err == nil {
		t.Fatal("storage binding was mutable")
	}
	candidate := Workspace{ID: "new", UserID: "owner", AgentKind: "hermes", DeploymentID: "model", CreatedAt: 2}
	created, err := s.EnsureWorkspace(ctx, candidate)
	if err != nil || created.ID != "new" || created.StorageKind != StorageRootfsPause {
		t.Fatal("new default reused legacy PVC", err)
	}
	again, err := s.EnsureWorkspace(ctx, Workspace{ID: "ignored", UserID: "owner", AgentKind: "hermes", DeploymentID: "model"})
	if err != nil || again.ID != "new" {
		t.Fatal("rootfs entry was not idempotent", err)
	}
	latest, err := s.RecentAgentStorageWorkspace(ctx, "owner", "hermes", StorageRootfsPause)
	if err != nil || latest.ID != "new" {
		t.Fatal("recent rootfs selection crossed storage", err)
	}
	legacy, err := s.RecentAgentStorageWorkspace(ctx, "owner", "hermes", StoragePVC)
	if err != nil || legacy.ID != "legacy" {
		t.Fatal("legacy workspace became inaccessible", err)
	}
}

func TestNewWorkspaceStorageRoundTripsAndRejectsInvalidCombination(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateUser(ctx, User{ID: "owner", Email: "roundtrip@test", PasswordHash: []byte("hash")}); err != nil {
		t.Fatal(err)
	}
	for _, w := range []Workspace{{ID: "hermes", AgentKind: "hermes"}, {ID: "openclaw", AgentKind: "openclaw"}} {
		w.UserID = "owner"
		w.DeploymentID = "model"
		if err = s.CreateWorkspace(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.CreateWorkspace(ctx, Workspace{ID: "bad", UserID: "owner", AgentKind: "openclaw", StorageKind: StorageRootfsPause}); err == nil {
		t.Fatal("OpenClaw silently changed storage contract")
	}
	if err = s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	for id, kind := range map[string]string{"hermes": StorageRootfsPause, "openclaw": StoragePVC} {
		w, err := s.WorkspaceByID(ctx, id)
		if err != nil || w.StorageKind != kind {
			t.Fatal("storage identity did not survive reopen", id, err)
		}
		owned, err := s.Workspace(ctx, id, "owner")
		if err != nil || owned.StorageKind != kind {
			t.Fatal("owner read omitted storage", err)
		}
	}
	all, err := s.Workspaces(ctx, "owner")
	if err != nil || len(all) != 2 {
		t.Fatal("workspace listing changed", err)
	}
}
