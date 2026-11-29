package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

func (s *Store) SubmitRunWithAttachments(ctx context.Context, t Task, key, message string, ids []string) (Task, bool, error) {
	return s.submitRun(ctx, t, key, message, ids)
}
func bindRunAttachments(ctx context.Context, tx *sql.Tx, t Task, ids []string) error {
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT user_id FROM workspaces WHERE id=?`, t.WorkspaceID).Scan(&owner); err != nil {
		return err
	}
	for ordinal, id := range ids {
		var ready bool
		if err := tx.QueryRowContext(ctx, `SELECT state='ready' FROM attachment_receipts WHERE id=? AND workspace_id=? AND owner_id=?`, id, t.WorkspaceID, owner).Scan(&ready); err != nil {
			return err
		}
		if !ready {
			return ErrAttachmentConflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO run_attachments(task_id,ordinal,attachment_id) VALUES(?,?,?)`, t.ID, ordinal, id); err != nil {
			return err
		}
	}
	return nil
}
func (s *Store) RunAttachments(ctx context.Context, taskID string) ([]Attachment, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT a.id,a.owner_id,a.workspace_id,a.name,a.size,a.sha256,a.state,a.created_at,a.error FROM run_attachments r JOIN attachment_receipts a ON a.id=r.attachment_id JOIN tasks t ON t.id=r.task_id WHERE r.task_id=? AND a.workspace_id=t.workspace_id ORDER BY r.ordinal`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Attachment{}
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		if a.State != "ready" {
			return nil, errors.New("bound attachment is unavailable")
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func runUserProjection(ctx context.Context, tx *sql.Tx, ids []string, message string) (string, error) {
	if len(ids) == 0 {
		return message, nil
	}
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM attachment_receipts WHERE id=?`, id).Scan(&name); err != nil {
			return "", err
		}
		names = append(names, name)
	}
	return message + "\n\n附件：" + strings.Join(names, "、"), nil
}
