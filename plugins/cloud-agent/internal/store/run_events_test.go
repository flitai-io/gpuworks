package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunSchemaRollbackAndIdempotentMigration(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{`CREATE TABLE schema_version(version INTEGER PRIMARY KEY)`, `CREATE TABLE tasks(id TEXT,workspace_id TEXT,state TEXT)`, `CREATE TRIGGER reject_run_marker BEFORE INSERT ON schema_version WHEN NEW.version=5 BEGIN SELECT RAISE(ABORT,'injected'); END`} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &Store{DB: db}
	ctx := context.Background()
	if err = s.EnsureRunSchema(ctx); err == nil {
		t.Fatal("migration succeeded")
	}
	var count int
	if err = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('run_inputs','run_events','run_event_budget')`).Scan(&count); err != nil || count != 0 {
		t.Fatal("partial migration retained", count, err)
	}
	if _, err = db.Exec(`DROP TRIGGER reject_run_marker`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.EnsureRunSchema(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM schema_version WHERE version=5`).Scan(&count); err != nil || count != 1 {
		t.Fatal("migration not idempotent", count, err)
	}
}
func TestRunEventsBoundsAndTerminalReservation(t *testing.T) {
	s, _ := runTestStore(t)
	ctx := context.Background()
	submitTestRun(t, s, "run", "a", "key", "hello")
	if _, err := s.ClaimRun(ctx, "run"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendRunEvent(ctx, "run", "run.completed", json.RawMessage(`{}`)); err == nil {
		t.Fatal("execution forged lifecycle event")
	}
	if _, err := s.AppendRunEvent(ctx, "run", "agent.message.delta", json.RawMessage(strings.Repeat("x", MaxRunEventBytes+1))); err == nil {
		t.Fatal("oversized event accepted")
	}
	data, _ := json.Marshal(map[string]string{"delta": strings.Repeat("x", 60000)})
	for range 20 {
		if _, err := s.AppendRunEvent(ctx, "run", "agent.message.delta", data); err != nil {
			t.Fatal(err)
		}
	}
	cursor := int64(0)
	seen := 0
	for {
		events, err := s.Events(ctx, "a", cursor, MaxRunEventPage+100)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) == 0 {
			break
		}
		total := 0
		for _, e := range events {
			if e.Seq <= cursor {
				t.Fatal("non-increasing cursor")
			}
			cursor = e.Seq
			total += len(e.Data)
			seen++
		}
		if total > MaxRunEventPageBytes || len(events) > MaxRunEventPage {
			t.Fatal("page budget exceeded")
		}
	}
	if seen != 22 {
		t.Fatal("pagination skipped events", seen)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Seed the exact remaining event count without thousands of O(n) admission
	// queries. This checks the actual append boundary and its terminal reserve.
	for i := seen; i < maxRunEvents-2; i++ {
		if _, err = tx.ExecContext(ctx, `INSERT INTO run_events(workspace_id,task_id,type,data,created_at) VALUES('a','run','agent.message.delta','{}',1)`); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE run_event_budget SET event_count=(SELECT COUNT(*) FROM run_events WHERE task_id='run'),event_bytes=(SELECT SUM(length(CAST(data AS BLOB))) FROM run_events WHERE task_id='run') WHERE task_id='run'`); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AppendRunEvent(ctx, "run", "agent.message.delta", json.RawMessage(`{}`)); !errors.Is(err, ErrRunEventLimit) {
		t.Fatal("run total event count unbounded", err)
	}
	if changed, err := s.FinishRun(ctx, "run", "unknown", "stream failed after event budget", ""); err != nil || !changed {
		t.Fatal("uncertainty reservation unavailable", err)
	}
	if changed, err := s.FinishRun(ctx, "run", "completed", "", ""); err != nil || !changed {
		t.Fatal("terminal reservation unavailable", err)
	}
}
func TestRecoveryEventsOnlyForRealChanges(t *testing.T) {
	s, _ := runTestStore(t)
	ctx := context.Background()
	if err := s.EnsureRecoverySchema(ctx); err != nil {
		t.Fatal(err)
	}
	// Legacy task gets only new observed transitions, never a fabricated accepted
	// or started event for work which predates the durable queue.
	if err := s.StartTask(ctx, Task{ID: "legacy", WorkspaceID: "a", State: "running"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.RecordGatewayRun(ctx, "legacy", "resp-id"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordGatewayRun(ctx, "legacy", "other-id"); err == nil {
		t.Fatal("identity rebound")
	}
	for range 2 {
		if err := s.MarkRecoveryUncertain(ctx, "legacy", "resp-id", "timeout"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MarkRecoveryUncertain(ctx, "legacy", "resp-id", "cache missing"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.FinishRecoveredTask(ctx, "legacy", "resp-id", "completed", "observed"); err != nil {
			t.Fatal(err)
		}
	}
	events, err := s.Events(ctx, "a", 0, 100)
	if err != nil || len(events) != 4 {
		t.Fatal("recovery event duplicated/lost", len(events), err)
	}
	if events[0].Type != "agent.run.bound" || events[1].Type != "run.unknown" || events[2].Type != "run.unknown" || events[3].Type != "run.completed" {
		t.Fatal("legacy history fabricated")
	}
	messages, err := s.Messages(ctx, "a")
	if err != nil || len(messages) != 0 {
		t.Fatal("empty assistant projected", err)
	}
}

func TestRunCompletionRetainsEightMiBBudget(t *testing.T) {
	s, _ := runTestStore(t)
	ctx := context.Background()
	submitTestRun(t, s, "run", "a", "key", "hello")
	if _, err := s.ClaimRun(ctx, "run"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRun(ctx, "run", "completed", "", strings.Repeat("x", (8<<20)+1)); err == nil {
		t.Fatal("oversized assistant accepted")
	}
	text := strings.Repeat("x", (4<<20)+1)
	if changed, err := s.FinishRun(ctx, "run", "completed", "", text); err != nil || !changed {
		t.Fatal("history page budget incorrectly limited output", err)
	}
	var length int
	if err := s.DB.QueryRowContext(ctx, `SELECT length(content) FROM messages WHERE role='assistant'`).Scan(&length); err != nil || length != len(text) {
		t.Fatal("assistant persistence truncated", length, err)
	}
	events, err := s.Events(ctx, "a", 0, 100)
	if err != nil || len(events) != 3 || len(events[2].Data) > 1024 {
		t.Fatal("terminal event embeds full output", err)
	}
}
func TestDisabledOwnerCannotSubmitRun(t *testing.T) {
	s, _ := runTestStore(t)
	ctx := context.Background()
	if err := s.Disable(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SubmitRun(ctx, Task{ID: "run", WorkspaceID: "a"}, "key", "hello"); err == nil {
		t.Fatal("disabled owner submitted")
	}
	events, err := s.Events(ctx, "a", 0, 100)
	if err != nil || len(events) != 0 {
		t.Fatal("disabled submission persisted events", err)
	}
}

func TestRunEventBudgetMigrationRetainsExistingEvents(t *testing.T) {
	s, _ := runTestStore(t)
	ctx := context.Background()
	submitTestRun(t, s, "run", "a", "key", "hello")
	if _, err := s.ClaimRun(ctx, "run"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `DROP TABLE run_event_budget`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.EnsureRunSchema(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AppendRunEvent(ctx, "run", "agent.message.delta", json.RawMessage(`{"delta":"x"}`)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.DB.QueryRowContext(ctx, `SELECT event_count FROM run_event_budget WHERE task_id='run'`).Scan(&count); err != nil || count != 3 {
		t.Fatal("existing event budget not recovered", count, err)
	}
}
