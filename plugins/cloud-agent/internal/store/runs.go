package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

func unixNow() int64 { return time.Now().Unix() }

// SubmitRun persists dispatch input, its user projection and acceptance together.
// Retry lookup precedes active-run admission, including retries after completion.
func (s *Store) SubmitRun(ctx context.Context, t Task, key, message string) (Task, bool, error) {
	return s.submitRun(ctx, t, key, message, nil)
}
func (s *Store) submitRun(ctx context.Context, t Task, key, message string, ids []string) (Task, bool, error) {
	if len(ids) > MaxTaskAttachments {
		return Task{}, false, errors.New("too many task attachments")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !AttachmentIDPattern.MatchString(id) || seen[id] {
			return Task{}, false, errors.New("invalid or duplicate attachment ID")
		}
		seen[id] = true
	}
	if t.ID == "" || t.WorkspaceID == "" || len(key) == 0 || len(key) > 128 || strings.TrimSpace(key) == "" || len(message) == 0 || len(message) > MaxRunInputBytes {
		return Task{}, false, errors.New("invalid run identity, idempotency key or input")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, false, err
	}
	defer tx.Rollback()
	var existingID, input string
	err = tx.QueryRowContext(ctx, `SELECT task_id,message FROM run_inputs WHERE workspace_id=? AND request_key=?`, t.WorkspaceID, key).Scan(&existingID, &input)
	if err == nil {
		existingIDs, readErr := attachmentIDs(ctx, tx, existingID)
		if readErr != nil {
			return Task{}, false, readErr
		}
		if input != message || !slices.Equal(existingIDs, ids) {
			return Task{}, false, ErrRunKeyConflict
		}
		existing, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id=?`, existingID))
		return existing, false, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Task{}, false, err
	}
	var enabled bool
	if err = tx.QueryRowContext(ctx, `SELECT u.disabled=0 FROM workspaces w JOIN users u ON u.id=w.user_id WHERE w.id=?`, t.WorkspaceID).Scan(&enabled); err != nil {
		return Task{}, false, err
	}
	if !enabled {
		return Task{}, false, errors.New("workspace owner is disabled")
	}
	var active int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE workspace_id=? AND state IN ('queued','running','unknown')`, t.WorkspaceID).Scan(&active); err != nil {
		return Task{}, false, err
	}
	if active > 0 {
		return Task{}, false, ErrTaskActive
	}
	t.State = "queued"
	t.Error = ""
	t.ArchiveState = "not_started"
	t.ArchiveError = ""
	if t.CreatedAt == 0 {
		t.CreatedAt = unixNow()
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO tasks(id,workspace_id,state,created_at,error) VALUES(?,?,?,?,?)`, t.ID, t.WorkspaceID, t.State, t.CreatedAt, t.Error); err != nil {
		return Task{}, false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO run_inputs(task_id,workspace_id,request_key,message) VALUES(?,?,?,?)`, t.ID, t.WorkspaceID, key, message); err != nil {
		return Task{}, false, err
	}
	if err = bindRunAttachments(ctx, tx, t, ids); err != nil {
		return Task{}, false, err
	}
	projection, err := runUserProjection(ctx, tx, ids, message)
	if err != nil {
		return Task{}, false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO messages(workspace_id,role,content,created_at) VALUES(?,'user',?,?)`, t.WorkspaceID, projection, t.CreatedAt); err != nil {
		return Task{}, false, err
	}
	data, _ := json.Marshal(map[string]string{"task_id": t.ID, "state": "queued"})
	if _, err = appendRunEvent(ctx, tx, t, "run.accepted", data, false); err != nil {
		return Task{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return Task{}, false, err
	}
	return t, true, nil
}
func (s *Store) RunInput(ctx context.Context, id string) (string, error) {
	var input string
	err := s.DB.QueryRowContext(ctx, `SELECT message FROM run_inputs WHERE task_id=?`, id).Scan(&input)
	return input, err
}
func pageLimit(limit int) int {
	if limit <= 0 || limit > MaxRunEventPage {
		return MaxRunEventPage
	}
	return limit
}
func (s *Store) QueuedRuns(ctx context.Context, limit int) ([]Task, error) {
	return s.QueuedRunsAfter(ctx, "", limit)
}

// QueuedRunsAfter permits a bounded worker scan to advance past deferred heads.
// Input sequence is immutable and retained after a run finishes, so the cursor
// remains usable even when its task is no longer queued.
func (s *Store) QueuedRunsAfter(ctx context.Context, afterTaskID string, limit int) ([]Task, error) {
	var after int64
	if afterTaskID != "" {
		if err := s.DB.QueryRowContext(ctx, `SELECT seq FROM run_inputs WHERE task_id=?`, afterTaskID).Scan(&after); err != nil {
			return nil, err
		}
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT t.id,t.workspace_id,t.state,t.created_at,t.error,t.archive_state,t.archive_error FROM tasks t JOIN run_inputs i ON i.task_id=t.id WHERE t.state='queued' AND i.seq>? ORDER BY i.seq LIMIT ?`, after, pageLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func (s *Store) ClaimRun(ctx context.Context, id string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	t, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id=?`, id))
	if err != nil {
		return false, err
	}
	if t.State != "queued" {
		return false, nil
	}
	result, err := tx.ExecContext(ctx, `UPDATE tasks SET state='running' WHERE id=? AND state='queued'`, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	data, _ := json.Marshal(map[string]string{"task_id": id, "state": "running"})
	if _, err = appendRunEvent(ctx, tx, t, "run.started", data, false); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
func (s *Store) ExecutingTasks(ctx context.Context, w string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE workspace_id=? AND state IN ('running','unknown')`, w).Scan(&n)
	return n > 0, err
}
