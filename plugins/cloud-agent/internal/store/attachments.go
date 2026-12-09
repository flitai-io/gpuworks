package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxAttachmentBytes          int64 = 32 << 20
	MaxWorkspaceAttachmentBytes int64 = 256 << 20
	MaxTotalAttachmentBytes     int64 = 1 << 30
	MaxTaskAttachments                = 16
	MaxWorkspaceAttachments           = 128
	MaxTotalAttachments               = 4096
)

var (
	AttachmentIDPattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	ErrAttachmentQuota    = errors.New("attachment quota exceeded")
	ErrAttachmentConflict = errors.New("attachment is receiving, bound to a run or unavailable")
)

type Attachment struct {
	ID          string `json:"id"`
	OwnerID     string `json:"-"`
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	State       string `json:"state"`
	CreatedAt   int64  `json:"created_at"`
	Error       string `json:"error,omitempty"`
}

func ValidAttachmentName(name string) bool {
	if strings.TrimSpace(name) == "" || len(name) > 240 || name == "." || name == ".." || !utf8.ValidString(name) || strings.ContainsAny(name, "/\\") {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

const attachmentColumns = `id,owner_id,workspace_id,name,size,sha256,state,created_at,error`

func scanAttachment(row taskScanner) (a Attachment, err error) {
	err = row.Scan(&a.ID, &a.OwnerID, &a.WorkspaceID, &a.Name, &a.Size, &a.SHA256, &a.State, &a.CreatedAt, &a.Error)
	return
}
func (s *Store) EnsureAttachmentSchema(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS attachment_receipts(id TEXT PRIMARY KEY,owner_id TEXT NOT NULL REFERENCES users(id),workspace_id TEXT NOT NULL REFERENCES workspaces(id),name TEXT NOT NULL,size INTEGER NOT NULL DEFAULT 0,sha256 TEXT NOT NULL DEFAULT '',state TEXT NOT NULL,created_at INTEGER NOT NULL,error TEXT NOT NULL DEFAULT '',reserved_bytes INTEGER NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS attachment_workspace ON attachment_receipts(workspace_id,created_at,id)`,
		`CREATE TABLE IF NOT EXISTS run_attachments(task_id TEXT NOT NULL REFERENCES tasks(id),ordinal INTEGER NOT NULL,attachment_id TEXT NOT NULL REFERENCES attachment_receipts(id),PRIMARY KEY(task_id,ordinal),UNIQUE(task_id,attachment_id))`,
		`CREATE INDEX IF NOT EXISTS run_attachment_id ON run_attachments(attachment_id)`,
		`INSERT OR IGNORE INTO schema_version VALUES(6)`,
	} {
		if _, err = tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *Store) ReserveAttachment(ctx context.Context, a Attachment, reserved int64) (Attachment, error) {
	if !AttachmentIDPattern.MatchString(a.ID) || !ValidAttachmentName(a.Name) || reserved < 0 || reserved > MaxAttachmentBytes {
		return a, errors.New("invalid attachment metadata")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return a, err
	}
	defer tx.Rollback()
	var enabled bool
	if err = tx.QueryRowContext(ctx, `SELECT u.disabled=0 FROM workspaces w JOIN users u ON u.id=w.user_id WHERE w.id=? AND w.user_id=?`, a.WorkspaceID, a.OwnerID).Scan(&enabled); err != nil {
		return a, err
	}
	if !enabled {
		return a, errors.New("attachment owner is disabled")
	}
	var count, workspaceCount int
	var total, workspaceBytes int64
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(reserved_bytes),0),COALESCE(SUM(workspace_id=?),0),COALESCE(SUM(CASE WHEN workspace_id=? THEN reserved_bytes ELSE 0 END),0) FROM attachment_receipts`, a.WorkspaceID, a.WorkspaceID).Scan(&count, &total, &workspaceCount, &workspaceBytes); err != nil {
		return a, err
	}
	if count >= MaxTotalAttachments || workspaceCount >= MaxWorkspaceAttachments || total+reserved > MaxTotalAttachmentBytes || workspaceBytes+reserved > MaxWorkspaceAttachmentBytes {
		return a, ErrAttachmentQuota
	}
	a.Size = 0
	a.SHA256 = ""
	a.State = "receiving"
	a.Error = ""
	a.CreatedAt = unixNow()
	if _, err = tx.ExecContext(ctx, `INSERT INTO attachment_receipts(id,owner_id,workspace_id,name,state,created_at,reserved_bytes) VALUES(?,?,?,?,?,?,?)`, a.ID, a.OwnerID, a.WorkspaceID, a.Name, a.State, a.CreatedAt, reserved); err != nil {
		return a, err
	}
	return a, tx.Commit()
}
func (s *Store) CompleteAttachment(ctx context.Context, a Attachment) (Attachment, error) {
	if a.Size < 0 || a.Size > MaxAttachmentBytes || !AttachmentIDPattern.MatchString(a.SHA256) {
		return a, errors.New("invalid attachment content identity")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return a, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE attachment_receipts SET state='ready',size=?,sha256=?,reserved_bytes=?,error='' WHERE id=? AND owner_id=? AND workspace_id=? AND state='receiving' AND reserved_bytes>=? AND EXISTS(SELECT 1 FROM users WHERE id=? AND disabled=0)`, a.Size, a.SHA256, a.Size, a.ID, a.OwnerID, a.WorkspaceID, a.Size, a.OwnerID)
	if err != nil {
		return a, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return a, err
	}
	if n != 1 {
		return a, ErrAttachmentConflict
	}
	if err = tx.Commit(); err != nil {
		return a, err
	}
	a.State = "ready"
	return a, nil
}

// FailAttachment releases a reservation only after the caller removed all owned
// staging/blob files. Failed receipts remain visible and can be explicitly deleted.
func (s *Store) FailAttachment(ctx context.Context, id, reason string) error {
	if len(reason) > 512 {
		reason = reason[:512]
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE attachment_receipts SET state='failed',reserved_bytes=0,error=? WHERE id=? AND state='receiving'`, reason, id)
	return err
}
func (s *Store) Attachment(ctx context.Context, owner, workspace, id string) (Attachment, error) {
	return scanAttachment(s.DB.QueryRowContext(ctx, `SELECT `+attachmentColumns+` FROM attachment_receipts WHERE id=? AND owner_id=? AND workspace_id=? AND EXISTS(SELECT 1 FROM users WHERE id=? AND disabled=0)`, id, owner, workspace, owner))
}
func (s *Store) Attachments(ctx context.Context, owner, workspace string) ([]Attachment, int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+attachmentColumns+` FROM attachment_receipts WHERE owner_id=? AND workspace_id=? AND EXISTS(SELECT 1 FROM users WHERE id=? AND disabled=0) ORDER BY created_at,id LIMIT ?`, owner, workspace, owner, MaxWorkspaceAttachments)
	if err != nil {
		return nil, 0, err
	}
	out := []Attachment{}
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		out = append(out, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	var used int64
	err = s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_bytes),0) FROM attachment_receipts WHERE owner_id=? AND workspace_id=?`, owner, workspace).Scan(&used)
	return out, used, err
}
func (s *Store) AttachmentCleanup(ctx context.Context) ([]Attachment, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+attachmentColumns+` FROM attachment_receipts WHERE state IN ('receiving','deleting') LIMIT ?`, MaxTotalAttachments)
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
		out = append(out, a)
	}
	return out, rows.Err()
}
func (s *Store) BeginAttachmentDelete(ctx context.Context, owner, workspace, id string) (Attachment, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Attachment{}, err
	}
	defer tx.Rollback()
	a, err := scanAttachment(tx.QueryRowContext(ctx, `SELECT `+attachmentColumns+` FROM attachment_receipts WHERE id=? AND owner_id=? AND workspace_id=? AND EXISTS(SELECT 1 FROM users WHERE id=? AND disabled=0)`, id, owner, workspace, owner))
	if err != nil {
		return a, err
	}
	if a.State != "ready" && a.State != "failed" && a.State != "deleting" {
		return a, ErrAttachmentConflict
	}
	var bound bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_attachments WHERE attachment_id=?)`, id).Scan(&bound); err != nil {
		return a, err
	}
	if bound {
		return a, ErrAttachmentConflict
	}
	if _, err = tx.ExecContext(ctx, `UPDATE attachment_receipts SET state='deleting' WHERE id=?`, id); err != nil {
		return a, err
	}
	a.State = "deleting"
	return a, tx.Commit()
}

// FinishAttachmentDelete releases quota after unlink+directory fsync. Keeping a
// tombstone and its reservation on unlink failure prevents unaccounted disk use.
func (s *Store) FinishAttachmentDelete(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM attachment_receipts WHERE id=? AND state='deleting' AND NOT EXISTS(SELECT 1 FROM run_attachments WHERE attachment_id=?)`, id, id)
	return err
}

func attachmentIDs(ctx context.Context, tx *sql.Tx, taskID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT attachment_id FROM run_attachments WHERE task_id=? ORDER BY ordinal`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// AttachmentReceiptState is for a receiver resolving its own commit outcome.
// It deliberately does not authorize downloads; a disabled owner must not make
// a known receiving receipt look absent and strand its byte reservation.
func (s *Store) AttachmentReceiptState(ctx context.Context, owner, workspace, id string) (string, error) {
	var state string
	err := s.DB.QueryRowContext(ctx, `SELECT state FROM attachment_receipts WHERE id=? AND owner_id=? AND workspace_id=?`, id, owner, workspace).Scan(&state)
	return state, err
}
