package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

type rotationFixture struct {
	sandbox cubesandbox.Sandbox
	err     error
}

func (f rotationFixture) Observe(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error) {
	return f.sandbox, f.err
}

func TestCredentialOnlyChangeRejectsNodeMigration(t *testing.T) {
	old := config{NodeID: "node", BrokerBaseURL: "http://broker"}
	old.Cube.APIKey = "old"
	next := old
	next.Cube.APIKey = "new"
	if !credentialOnlyChange(old, next) {
		t.Fatal("credential-only rejected")
	}
	next.Cube.TemplateID = "other"
	if credentialOnlyChange(old, next) {
		t.Fatal("template migration accepted")
	}
}

func TestCredentialRotationConfirmsOriginalPausedOwnership(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	if err = db.CreateUser(ctx, store.User{ID: "owner", Email: "owner@test", PasswordHash: []byte("hash")}); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateWorkspace(ctx, store.Workspace{ID: "workspace", UserID: "owner"}); err != nil {
		t.Fatal(err)
	}
	lease := store.Lease{WorkspaceID: "workspace", SandboxID: "sandbox", State: "stopped"}
	if err = db.SaveLease(ctx, lease); err != nil {
		t.Fatal(err)
	}
	original := cubesandbox.Sandbox{ID: "sandbox", WorkspaceID: "workspace", OwnerID: "owner", Known: true}
	if err = verifyCredentialRotation(ctx, db, rotationFixture{sandbox: original}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []rotationFixture{{err: errors.New("unauthorized")}, {sandbox: cubesandbox.Sandbox{ID: "sandbox", WorkspaceID: "workspace", OwnerID: "other", Known: true}}, {sandbox: cubesandbox.Sandbox{ID: "new", WorkspaceID: "workspace", OwnerID: "owner", Known: true}}, {sandbox: cubesandbox.Sandbox{ID: "sandbox", WorkspaceID: "workspace", OwnerID: "owner", Known: true, Running: true}}} {
		if verifyCredentialRotation(ctx, db, bad) == nil {
			t.Fatal("unverified credential swap accepted")
		}
	}
	lease.State = "unknown"
	if err = db.SaveLease(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if verifyCredentialRotation(ctx, db, rotationFixture{sandbox: original}) == nil {
		t.Fatal("unknown lease accepted")
	}
}
