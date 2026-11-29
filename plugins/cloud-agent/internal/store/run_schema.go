package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
)

const (
	MaxRunOutputBytes     = 8 << 20
	MaxRunReasonBytes     = 4096
	MaxRunInputBytes      = 1 << 20
	MaxRunEventBytes      = 64 << 10
	MaxRunEventPage       = 200
	MaxRunEventPageBytes  = 1 << 20
	maxRunEvents          = 8192
	maxRunEventTotalBytes = 16 << 20
)

var (
	ErrRunKeyConflict = errors.New("idempotency key already has a different run input")
	ErrRunEventLimit  = errors.New("run event budget exceeded")
	runEventType      = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
)

type RunEvent struct {
	Seq         int64           `json:"seq"`
	WorkspaceID string          `json:"workspace_id"`
	TaskID      string          `json:"task_id"`
	Type        string          `json:"type"`
	Data        json.RawMessage `json:"data"`
	CreatedAt   int64           `json:"created_at"`
}

// EnsureRunSchema adds durable inputs and an ordered event log without rewriting
// legacy tasks. Keeping each extension and its marker in one transaction makes
// an interrupted migration retryable. It never chooses a winner among old runs.
func (s *Store) EnsureRunSchema(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var budgetExists bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='run_event_budget')`).Scan(&budgetExists); err != nil {
		return err
	}
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS run_inputs(seq INTEGER PRIMARY KEY AUTOINCREMENT,task_id TEXT NOT NULL UNIQUE REFERENCES tasks(id),workspace_id TEXT NOT NULL REFERENCES workspaces(id),request_key TEXT NOT NULL,message TEXT NOT NULL,UNIQUE(workspace_id,request_key))`,
		`CREATE TABLE IF NOT EXISTS run_events(seq INTEGER PRIMARY KEY AUTOINCREMENT,workspace_id TEXT NOT NULL REFERENCES workspaces(id),task_id TEXT NOT NULL REFERENCES tasks(id),type TEXT NOT NULL,data TEXT NOT NULL,created_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS run_event_budget(task_id TEXT PRIMARY KEY REFERENCES tasks(id),event_count INTEGER NOT NULL,event_bytes INTEGER NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS run_event_workspace_seq ON run_events(workspace_id,seq)`,
		`CREATE INDEX IF NOT EXISTS run_event_task ON run_events(task_id)`,
		`CREATE INDEX IF NOT EXISTS task_unfinished_workspaces ON tasks(workspace_id) WHERE state IN ('queued','running','unknown')`,
		`INSERT OR IGNORE INTO schema_version VALUES(5)`,
	} {
		if _, err = tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if !budgetExists {
		if _, err = tx.ExecContext(ctx, `INSERT INTO run_event_budget SELECT task_id,COUNT(*),SUM(length(CAST(data AS BLOB))) FROM run_events GROUP BY task_id`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type taskScanner interface{ Scan(...any) error }

const taskColumns = `id,workspace_id,state,created_at,error,archive_state,archive_error`

func scanTask(row taskScanner) (t Task, err error) {
	err = row.Scan(&t.ID, &t.WorkspaceID, &t.State, &t.CreatedAt, &t.Error, &t.ArchiveState, &t.ArchiveError)
	return
}
func (s *Store) TaskByID(ctx context.Context, id string) (Task, error) {
	return scanTask(s.DB.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id=?`, id))
}

// All helpers called during a transaction use that transaction, never s.DB:
// the store deliberately has one connection and cannot borrow a second one.
func appendRunEvent(ctx context.Context, tx *sql.Tx, t Task, kind string, data json.RawMessage, final bool) (RunEvent, error) {
	event := RunEvent{WorkspaceID: t.WorkspaceID, TaskID: t.ID, Type: kind, Data: data}
	if !runEventType.MatchString(kind) || len(data) > MaxRunEventBytes || !json.Valid(data) {
		return event, errors.New("invalid or oversized run event")
	}
	var count, total int
	if err := tx.QueryRowContext(ctx, `SELECT event_count,event_bytes FROM run_event_budget WHERE task_id=?`, t.ID).Scan(&count, &total); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return event, err
	}
	maxCount, maxBytes := maxRunEvents, maxRunEventTotalBytes
	if !final {
		// Preserve both an uncertainty transition and its later observed terminal
		// result when ordinary deltas consume their entire budget.
		reserve := 2
		if kind == "run.unknown" {
			reserve = 1
		}
		maxCount -= reserve
		maxBytes -= reserve * MaxRunEventBytes
	}
	if count >= maxCount || total+len(data) > maxBytes {
		return event, ErrRunEventLimit
	}
	event.CreatedAt = unixNow()
	result, err := tx.ExecContext(ctx, `INSERT INTO run_events(workspace_id,task_id,type,data,created_at) VALUES(?,?,?,?,?)`, t.WorkspaceID, t.ID, kind, string(data), event.CreatedAt)
	if err != nil {
		return event, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO run_event_budget(task_id,event_count,event_bytes) VALUES(?,1,?) ON CONFLICT(task_id) DO UPDATE SET event_count=event_count+1,event_bytes=event_bytes+excluded.event_bytes`, t.ID, len(data)); err != nil {
		return event, err
	}
	event.Seq, err = result.LastInsertId()
	return event, err
}
