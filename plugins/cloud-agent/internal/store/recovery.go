package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

var gatewayRunID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// RecoveryTask contains only facts needed to reconcile an unfinished run. A
// Gateway response ID is also its run ID in the pinned OpenClaw protocol.
type RecoveryTask struct {
	ID           string
	WorkspaceID  string
	State        string
	CreatedAt    int64
	GatewayRunID string
}

// EnsureRecoverySchema is separate from Open so plugin startup opts into the
// versioned extension. The column and marker always commit or roll back together.
func (s *Store) EnsureRecoverySchema(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info(tasks)")
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notNull, pk int
		var name, kind string
		var defaultValue any
		if err = rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "gateway_run_id" {
			found = true
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !found {
		if _, err = tx.ExecContext(ctx, `ALTER TABLE tasks ADD COLUMN gateway_run_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_version VALUES(4)`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) RecordGatewayRun(ctx context.Context, taskID, runID string) error {
	if !gatewayRunID.MatchString(runID) {
		return errors.New("invalid Gateway run identity")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current string
	t, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id=?`, taskID))
	if err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, `SELECT gateway_run_id FROM tasks WHERE id=?`, taskID).Scan(&current); err != nil {
		return err
	}
	if t.State != "running" && t.State != "unknown" {
		return errors.New("task is no longer active")
	}
	if current == runID {
		return nil
	}
	if current != "" {
		return errors.New("task run identity changed")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE tasks SET gateway_run_id=? WHERE id=? AND gateway_run_id=''`, runID, taskID); err != nil {
		return err
	}
	var driver string
	if err = tx.QueryRowContext(ctx, `SELECT agent_kind FROM workspaces WHERE id=?`, t.WorkspaceID).Scan(&driver); err != nil {
		return err
	}
	data, _ := json.Marshal(map[string]string{"driver": driver, "run_id": runID})
	if _, err = appendRunEvent(ctx, tx, t, "agent.run.bound", data, false); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) RecoveryTasks(ctx context.Context, workspace string) ([]RecoveryTask, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,workspace_id,state,created_at,gateway_run_id FROM tasks WHERE workspace_id=? AND state IN ('running','unknown') LIMIT 100`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecoveryTask{}
	for rows.Next() {
		var task RecoveryTask
		if err = rows.Scan(&task.ID, &task.WorkspaceID, &task.State, &task.CreatedAt, &task.GatewayRunID); err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

// FinishRecoveredTask cannot settle another run or overwrite an already-final
// task when the live stream or a concurrent observer wins the race.
func (s *Store) FinishRecoveredTask(ctx context.Context, taskID, runID, state, reason string) (bool, error) {
	return s.FinishRecoveredTaskWithOutput(ctx, taskID, runID, state, reason, "")
}

// Output is accepted only from a native status response for this exact run.
func (s *Store) FinishRecoveredTaskWithOutput(ctx context.Context, taskID, runID, state, reason, output string) (bool, error) {
	if len(reason) > MaxRunReasonBytes || len(output) > MaxRunOutputBytes {
		return false, errors.New("recovered output exceeds the bounded run contract")
	}
	if state != "completed" && state != "failed" {
		return false, fmt.Errorf("unsupported recovered task state %q", state)
	}
	if state != "completed" && output != "" {
		return false, errors.New("only verified completion may persist an assistant projection")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	t, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id=? AND gateway_run_id=?`, taskID, runID))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	changed, err := finishRunTx(ctx, tx, t, state, reason, output)
	if err != nil || !changed {
		return changed, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// MarkUnidentifiedTask records uncertainty without adopting an unrelated run.
// The caller must first claim process-local task ownership; chat registers its
// task before inserting the durable row, so this cannot relabel a live handler.
func (s *Store) MarkUnidentifiedTask(ctx context.Context, taskID string) error {
	return s.markRecoveryUnknown(ctx, taskID, "", "Gateway run identity was not recorded before interruption; task retained for explicit reconciliation")
}
func (s *Store) MarkRecoveryUncertain(ctx context.Context, taskID, runID, reason string) error {
	if len(reason) > MaxRunReasonBytes {
		reason = reason[:MaxRunReasonBytes]
	}
	return s.markRecoveryUnknown(ctx, taskID, runID, reason)
}
func (s *Store) markRecoveryUnknown(ctx context.Context, id, runID, reason string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id=? AND gateway_run_id=?`, id, runID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if t.State != "running" && t.State != "unknown" {
		return nil
	}
	changed, err := finishRunTx(ctx, tx, t, "unknown", reason, "")
	if err != nil || !changed {
		return err
	}
	return tx.Commit()
}
