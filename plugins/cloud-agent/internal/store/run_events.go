package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

func (s *Store) AppendRunEvent(ctx context.Context, id, kind string, data json.RawMessage) (RunEvent, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return RunEvent{}, err
	}
	defer tx.Rollback()
	t, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id=?`, id))
	if err != nil {
		return RunEvent{}, err
	}
	if t.State != "running" {
		return RunEvent{}, errors.New("only running runs accept execution events")
	}
	// Lifecycle events are owned by transitions so consumers cannot observe an
	// accepted/completed event which contradicts the durable task state.
	if kind == "run.accepted" || kind == "run.started" || kind == "run.completed" || kind == "run.failed" || kind == "run.unknown" {
		return RunEvent{}, errors.New("reserved run event type")
	}
	event, err := appendRunEvent(ctx, tx, t, kind, data, false)
	if err != nil {
		return RunEvent{}, err
	}
	if err = tx.Commit(); err != nil {
		return RunEvent{}, err
	}
	return event, nil
}
func (s *Store) Events(ctx context.Context, workspace string, after int64, limit int) ([]RunEvent, error) {
	if after < 0 {
		return nil, errors.New("negative event cursor")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT seq,workspace_id,task_id,type,data,created_at FROM run_events WHERE workspace_id=? AND seq>? ORDER BY seq LIMIT ?`, workspace, after, pageLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunEvent{}
	total := 0
	for rows.Next() {
		var e RunEvent
		var data string
		if err = rows.Scan(&e.Seq, &e.WorkspaceID, &e.TaskID, &e.Type, &data, &e.CreatedAt); err != nil {
			return nil, err
		}
		if total+len(data) > MaxRunEventPageBytes {
			break
		}
		e.Data = json.RawMessage(data)
		total += len(data)
		out = append(out, e)
	}
	return out, rows.Err()
}

// FinishRun atomically records the durable outcome, optional assistant projection
// and corresponding event. A repeated terminal write never duplicates either.
// Unknown is retained, never returned to queued by this API.
func (s *Store) FinishRun(ctx context.Context, id, state, reason, assistant string) (bool, error) {
	if state != "completed" && state != "failed" && state != "unknown" {
		return false, errors.New("invalid run outcome")
	}
	if len(reason) > MaxRunReasonBytes || len(assistant) > MaxRunOutputBytes {
		return false, errors.New("run outcome exceeds persistence budget")
	}
	if state != "completed" && assistant != "" {
		return false, errors.New("only verified completion may persist an assistant projection")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	t, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id=?`, id))
	if err != nil {
		return false, err
	}
	changed, err := finishRunTx(ctx, tx, t, state, reason, assistant)
	if err != nil || !changed {
		return changed, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
func finishRunTx(ctx context.Context, tx *sql.Tx, t Task, state, reason, assistant string) (bool, error) {
	if t.State == "completed" || t.State == "failed" || (t.State == state && t.Error == reason) {
		return false, nil
	}
	if t.State != "running" && t.State != "unknown" && !(t.State == "queued" && state == "failed") {
		return false, errors.New("run cannot finish from its current state")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET state=?,error=? WHERE id=? AND state=?`, state, reason, t.ID, t.State); err != nil {
		return false, err
	}
	data := map[string]any{"task_id": t.ID, "state": state, "reason": reason}
	if assistant != "" {
		result, err := tx.ExecContext(ctx, `INSERT INTO messages(workspace_id,role,content,created_at) VALUES(?,'assistant',?,?)`, t.WorkspaceID, assistant, unixNow())
		if err != nil {
			return false, err
		}
		messageID, err := result.LastInsertId()
		if err != nil {
			return false, err
		}
		data["message_id"] = messageID
	}
	encoded, _ := json.Marshal(data)
	if _, err := appendRunEvent(ctx, tx, t, "run."+state, encoded, state != "unknown"); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) CurrentEventSequence(ctx context.Context, workspace string) (int64, error) {
	var seq int64
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM run_events WHERE workspace_id=?`, workspace).Scan(&seq)
	return seq, err
}
func (s *Store) HasRunEventsAfter(ctx context.Context, workspace string, after int64) (bool, error) {
	var exists bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_events WHERE workspace_id=? AND seq>?)`, workspace, after).Scan(&exists)
	return exists, err
}
