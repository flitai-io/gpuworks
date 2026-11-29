package harness

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"gpuworks.ai/cloud-agent/internal/store"
)

func TestQueuedRunSurvivesDatabaseReopenWithoutReplayingOtherStates(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "runs.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if db != nil {
			db.DB.Close()
		}
	})
	if err = db.CreateUser(ctx, store.User{ID: "user", Email: "user@example.invalid", PasswordHash: []byte("fixture")}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"queued", "running", "unknown"} {
		if err = db.CreateWorkspace(ctx, store.Workspace{ID: id, UserID: "user", DeploymentID: "deployment"}); err != nil {
			t.Fatal(err)
		}
		if _, created, e := db.SubmitRun(ctx, store.Task{ID: id, WorkspaceID: id}, "request-key", "durable input "+id); e != nil || !created {
			t.Fatalf("submit: %v %v", created, e)
		}
		if id != "queued" {
			if changed, e := db.ClaimRun(ctx, id); e != nil || !changed {
				t.Fatalf("seed claim: %v %v", changed, e)
			}
		}
		if id == "unknown" {
			if _, e := db.FinishRun(ctx, id, "unknown", "native outcome uncertain", ""); e != nil {
				t.Fatal(e)
			}
		}
	}
	// Intent exists before any runner, so closing/reopening simulates a crash
	// between HTTP acceptance and dispatch without inventing native completion.
	if err = db.DB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var executed atomic.Int32
	e := executorFixture{execute: func(ctx context.Context, task store.Task, _ Prepared) (Result, error) {
		executed.Add(1)
		input, err := db.RunInput(ctx, task.ID)
		if err != nil {
			return Result{}, err
		}
		if task.ID != "queued" || input != "durable input queued" {
			t.Error("wrong durable input dispatched")
		}
		return Result{State: "completed", Verified: true, Text: "verified answer"}, nil
	}}
	r := startFixture(t, ctx, db, e, &ownerFixture{}, 2)
	eventually(t, func() bool { task, e := db.TaskByID(ctx, "queued"); return e == nil && task.State == "completed" })
	if err = r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if executed.Load() != 1 {
		t.Fatal("reopen dispatched running/unknown work")
	}
	for _, id := range []string{"running", "unknown"} {
		task, e := db.TaskByID(ctx, id)
		if e != nil || task.State != id {
			t.Fatalf("retained state changed: %s %v", id, e)
		}
	}
	events, err := db.Events(ctx, "queued", 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Type != "run.accepted" || events[1].Type != "run.started" || events[2].Type != "run.completed" {
		t.Fatal("durable lifecycle event sequence is incomplete")
	}
}
