package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func runTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "run.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	ctx := context.Background()
	if err = s.CreateUser(ctx, User{ID: "owner", Email: "run@test", PasswordHash: []byte("hash")}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err = s.CreateWorkspace(ctx, Workspace{ID: id, UserID: "owner", DeploymentID: "deploy", Model: ModelSnapshot{InstanceEpoch: "epoch"}}); err != nil {
			t.Fatal(err)
		}
	}
	return s, path
}
func submitTestRun(t *testing.T, s *Store, id, w, key, message string) Task {
	t.Helper()
	task, created, err := s.SubmitRun(context.Background(), Task{ID: id, WorkspaceID: w}, key, message)
	if err != nil || !created {
		t.Fatalf("submit created=%v err=%v", created, err)
	}
	return task
}
func TestSubmitRunIdempotencySurvivesTerminalAndReopen(t *testing.T) {
	s, path := runTestStore(t)
	ctx := context.Background()
	original := submitTestRun(t, s, "first", "a", "key", "hello")
	if active, err := s.ActiveTasks(ctx, "a"); err != nil || !active {
		t.Fatal("queued not active", err)
	}
	if executing, err := s.ExecutingTasks(ctx, "a"); err != nil || executing {
		t.Fatal("queued counted as executing", err)
	}
	for i := 0; i < 2; i++ {
		got, created, err := s.SubmitRun(ctx, Task{ID: "retry", WorkspaceID: "a"}, "key", "hello")
		if err != nil || created || got.ID != original.ID {
			t.Fatal("retry not idempotent", err)
		}
	}
	if _, _, err := s.SubmitRun(ctx, Task{ID: "conflict", WorkspaceID: "a"}, "key", "different"); !errors.Is(err, ErrRunKeyConflict) {
		t.Fatal("payload conflict accepted", err)
	}
	if claimed, err := s.ClaimRun(ctx, original.ID); err != nil || !claimed {
		t.Fatal("claim failed", err)
	}
	if changed, err := s.FinishRun(ctx, original.ID, "completed", "", "answer"); err != nil || !changed {
		t.Fatal("finish failed", err)
	}
	if changed, err := s.FinishRun(ctx, original.ID, "completed", "", "duplicate"); err != nil || changed {
		t.Fatal("terminal repeated", err)
	}
	s.DB.Close()
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.DB.Close()
	got, created, err := reopened.SubmitRun(ctx, Task{ID: "retry-final", WorkspaceID: "a"}, "key", "hello")
	if err != nil || created || got.ID != original.ID || got.State != "completed" {
		t.Fatal("terminal retry lost", err)
	}
	messages, err := reopened.Messages(ctx, "a")
	if err != nil || len(messages) != 2 {
		t.Fatal("projection duplicated", len(messages), err)
	}
	events, err := reopened.Events(ctx, "a", 0, 100)
	if err != nil || len(events) != 3 || events[2].Type != "run.completed" {
		t.Fatal("events lost", len(events), err)
	}
	var data map[string]any
	if err = json.Unmarshal(events[2].Data, &data); err != nil || data["message_id"] == nil || data["message"] != nil {
		t.Fatal("terminal event lacks projection reference", err)
	}
}
func TestConcurrentRunSubmissionHasOneWinner(t *testing.T) {
	s, _ := runTestStore(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	results := make(chan error, 16)
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, err := s.SubmitRun(ctx, Task{ID: fmt.Sprint(i), WorkspaceID: "a"}, fmt.Sprint(i), "input")
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if !errors.Is(err, ErrTaskActive) {
			t.Fatal(err)
		}
	}
	if accepted != 1 {
		t.Fatal("multiple run admission", accepted)
	}
	if err := s.StartTask(ctx, Task{ID: "legacy", WorkspaceID: "a", State: "running"}); !errors.Is(err, ErrTaskActive) {
		t.Fatal("legacy bypassed queued admission", err)
	}
}
func TestRunQueueAndEventsDurableOrderedAndScoped(t *testing.T) {
	s, path := runTestStore(t)
	ctx := context.Background()
	submitTestRun(t, s, "z", "a", "a-key", "a-input")
	submitTestRun(t, s, "a", "b", "b-key", "b-input")
	s.DB.Close()
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.DB.Close()
	queue, err := reopened.QueuedRuns(ctx, 100)
	if err != nil || len(queue) != 2 || queue[0].ID != "z" || queue[1].ID != "a" {
		t.Fatal("queue sequence lost", queue, err)
	}
	if input, err := reopened.RunInput(ctx, "z"); err != nil || input != "a-input" {
		t.Fatal("input lost", err)
	}
	first, err := reopened.Events(ctx, "a", 0, 1)
	if err != nil || len(first) != 1 || first[0].WorkspaceID != "a" {
		t.Fatal("event workspace leakage", err)
	}
	other, err := reopened.Events(ctx, "b", first[0].Seq, 1)
	if err != nil || len(other) != 1 || other[0].WorkspaceID != "b" {
		t.Fatal("cross workspace cursor wrong", err)
	}
	if _, err = reopened.ClaimRun(ctx, "z"); err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.FinishRun(ctx, "z", "unknown", "uncertain", ""); err != nil {
		t.Fatal(err)
	}
	if claimed, err := reopened.ClaimRun(ctx, "z"); err != nil || claimed {
		t.Fatal("unknown redispatched", err)
	}
	queue, err = reopened.QueuedRuns(ctx, 100)
	if err != nil || len(queue) != 1 || queue[0].WorkspaceID != "b" {
		t.Fatal("unknown in queue", err)
	}
	seq, err := reopened.CurrentEventSequence(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if more, err := reopened.HasRunEventsAfter(ctx, "a", seq); err != nil || more {
		t.Fatal("cursor did not converge", err)
	}
}
func TestRunTransactionsRollbackAllProjections(t *testing.T) {
	for _, stage := range []string{"submit", "claim", "finish", "bind"} {
		t.Run(stage, func(t *testing.T) {
			s, _ := runTestStore(t)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if stage != "submit" {
				submitTestRun(t, s, "run", "a", "key", "hello")
			}
			if stage == "finish" || stage == "bind" {
				if _, err := s.ClaimRun(ctx, "run"); err != nil {
					t.Fatal(err)
				}
			}
			if stage == "bind" {
				if err := s.EnsureRecoverySchema(ctx); err != nil {
					t.Fatal(err)
				}
			}
			kind := map[string]string{"submit": "run.accepted", "claim": "run.started", "finish": "run.completed", "bind": "agent.run.bound"}[stage]
			q := `CREATE TRIGGER reject_event BEFORE INSERT ON run_events WHEN NEW.type='` + kind + `' BEGIN SELECT RAISE(ABORT,'injected'); END`
			if _, err := s.DB.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
			var err error
			switch stage {
			case "submit":
				_, _, err = s.SubmitRun(ctx, Task{ID: "run", WorkspaceID: "a"}, "key", "hello")
			case "claim":
				_, err = s.ClaimRun(ctx, "run")
			case "finish":
				_, err = s.FinishRun(ctx, "run", "completed", "", "answer")
			case "bind":
				err = s.RecordGatewayRun(ctx, "run", "resp-test")
			}
			if err == nil {
				t.Fatal("injected transaction succeeded")
			}
			task, readErr := s.TaskByID(ctx, "run")
			if stage == "submit" {
				if !errors.Is(readErr, sql.ErrNoRows) {
					t.Fatal("task survived rollback", readErr)
				}
				if _, err = s.RunInput(ctx, "run"); !errors.Is(err, sql.ErrNoRows) {
					t.Fatal("input survived rollback", err)
				}
			} else if readErr != nil || task.State == "completed" || (stage == "claim" && task.State != "queued") {
				t.Fatal("state survived rollback", readErr)
			}
			messages, err := s.Messages(ctx, "a")
			want := 1
			if stage == "submit" {
				want = 0
			}
			if err != nil || len(messages) != want {
				t.Fatal("message survived rollback", len(messages), err)
			}
			var actual, budget int
			if err = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_events WHERE task_id='run'`).Scan(&actual); err != nil {
				t.Fatal(err)
			}
			if err = s.DB.QueryRowContext(ctx, `SELECT COALESCE((SELECT event_count FROM run_event_budget WHERE task_id='run'),0)`).Scan(&budget); err != nil || budget != actual {
				t.Fatal("event counter survived rollback", actual, budget, err)
			}
			if stage == "bind" {
				var runID string
				if err = s.DB.QueryRowContext(ctx, `SELECT gateway_run_id FROM tasks WHERE id='run'`).Scan(&runID); err != nil || runID != "" {
					t.Fatal("binding survived rollback", err)
				}
			}
		})
	}
}

func TestQueuedRunsAfterRetainsFinishedCursor(t *testing.T) {
	s, _ := runTestStore(t)
	ctx := context.Background()
	submitTestRun(t, s, "head", "a", "key-a", "a")
	submitTestRun(t, s, "tail", "b", "key-b", "b")
	first, err := s.QueuedRunsAfter(ctx, "", 1)
	if err != nil || len(first) != 1 || first[0].ID != "head" {
		t.Fatal("first queue page", err)
	}
	if _, err = s.FinishRun(ctx, "head", "failed", "not dispatched", ""); err != nil {
		t.Fatal(err)
	}
	second, err := s.QueuedRunsAfter(ctx, "head", 1)
	if err != nil || len(second) != 1 || second[0].ID != "tail" {
		t.Fatal("finished cursor lost next run", err)
	}
	end, err := s.QueuedRunsAfter(ctx, "tail", 1)
	if err != nil || len(end) != 0 {
		t.Fatal("queue cursor did not terminate", err)
	}
}
