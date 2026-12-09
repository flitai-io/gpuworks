// Package store owns durable accounts, sessions, conversations and sandbox leases.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "github.com/glebarez/go-sqlite"
	"gpuworks.ai/cloud-agent/internal/storagekind"
	"time"
)

type Store struct{ DB *sql.DB }
type User struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	PasswordHash []byte `json:"-"`
	Disabled     bool   `json:"disabled"`
}
type Workspace struct {
	AgentKind    string        `json:"agent_kind"`
	StorageKind  string        `json:"storage_kind"`
	ID           string        `json:"id"`
	UserID       string        `json:"user_id"`
	DeploymentID string        `json:"deployment_id"`
	CreatedAt    int64         `json:"created_at"`
	Model        ModelSnapshot `json:"model"`
}
type Lease struct {
	WorkspaceID      string `json:"workspace_id"`
	SandboxID        string `json:"sandbox_id"`
	OperationID      string `json:"operation_id"`
	State            string `json:"state"`
	LastActive       int64  `json:"last_active"`
	Error            string `json:"error,omitempty"`
	BrokerGeneration string `json:"-"`
	BrokerExpiresAt  int64  `json:"-"`
}
type Message struct {
	ID          int64  `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Role        string `json:"role"`
	Content     string `json:"content"`
	CreatedAt   int64  `json:"created_at"`
}

func Open(path string) (*Store, error) {
	db, e := sql.Open("sqlite", path)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	s := &Store{db}
	if e = s.migrate(context.Background()); e != nil {
		db.Close()
		return nil, e
	}
	if e = s.EnsureRunSchema(context.Background()); e != nil {
		db.Close()
		return nil, e
	}
	if e = s.EnsureAttachmentSchema(context.Background()); e != nil {
		db.Close()
		return nil, e
	}
	if e = s.EnsureAgentSchema(context.Background()); e != nil {
		db.Close()
		return nil, e
	}
	if e = s.EnsureStorageSchema(context.Background()); e != nil {
		db.Close()
		return nil, e
	}
	return s, nil
}
func (s *Store) migrate(ctx context.Context) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	statements := []string{
		`CREATE TABLE IF NOT EXISTS schema_version(version INTEGER PRIMARY KEY)`,
		`CREATE TABLE IF NOT EXISTS users(id TEXT PRIMARY KEY,email TEXT NOT NULL UNIQUE,password_hash BLOB NOT NULL,disabled INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE IF NOT EXISTS sessions(token_hash TEXT PRIMARY KEY,user_id TEXT NOT NULL REFERENCES users(id),expires_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS workspaces(id TEXT PRIMARY KEY,user_id TEXT NOT NULL REFERENCES users(id),deployment_id TEXT NOT NULL,created_at INTEGER NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS workspace_owner ON workspaces(user_id,created_at)`,
		`CREATE TABLE IF NOT EXISTS leases(workspace_id TEXT PRIMARY KEY REFERENCES workspaces(id),sandbox_id TEXT NOT NULL,operation_id TEXT NOT NULL,state TEXT NOT NULL,last_active INTEGER NOT NULL,error TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE IF NOT EXISTS messages(id INTEGER PRIMARY KEY AUTOINCREMENT,workspace_id TEXT NOT NULL REFERENCES workspaces(id),role TEXT NOT NULL,content TEXT NOT NULL,created_at INTEGER NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS message_workspace ON messages(workspace_id,id)`,
		`CREATE TABLE IF NOT EXISTS tasks(id TEXT PRIMARY KEY,workspace_id TEXT NOT NULL REFERENCES workspaces(id),state TEXT NOT NULL,created_at INTEGER NOT NULL,error TEXT NOT NULL DEFAULT '')`,
		`CREATE INDEX IF NOT EXISTS task_workspace_state ON tasks(workspace_id,state)`,
		`CREATE INDEX IF NOT EXISTS task_workspace_created ON tasks(workspace_id,created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS task_active_workspaces ON tasks(workspace_id) WHERE state IN ('running','unknown')`,
		`INSERT OR IGNORE INTO schema_version VALUES(1)`,
	}
	for _, q := range statements {
		if _, e = tx.ExecContext(ctx, q); e != nil {
			return fmt.Errorf("migrate: %w", e)
		}
	}
	for _, col := range []struct{ table, name, ddl string }{{"workspaces", "model_snapshot", "TEXT NOT NULL DEFAULT ''"}, {"leases", "broker_generation", "TEXT NOT NULL DEFAULT ''"}, {"leases", "broker_expires_at", "INTEGER NOT NULL DEFAULT 0"}, {"tasks", "archive_state", "TEXT NOT NULL DEFAULT 'not_started'"}, {"tasks", "archive_error", "TEXT NOT NULL DEFAULT ''"}} {
		rows, e := tx.QueryContext(ctx, "PRAGMA table_info("+col.table+")")
		if e != nil {
			return e
		}
		found := false
		for rows.Next() {
			var cid, notnull, pk int
			var name, kind string
			var def any
			if e = rows.Scan(&cid, &name, &kind, &notnull, &def, &pk); e != nil {
				rows.Close()
				return e
			}
			if name == col.name {
				found = true
			}
		}
		if e = rows.Err(); e != nil {
			rows.Close()
			return e
		}
		rows.Close()
		if !found {
			if _, e = tx.ExecContext(ctx, "ALTER TABLE "+col.table+" ADD COLUMN "+col.name+" "+col.ddl); e != nil {
				return e
			}
		}
	}
	if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_version VALUES(2),(3)`); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) CreateUser(ctx context.Context, u User) error {
	_, e := s.DB.ExecContext(ctx, `INSERT INTO users(id,email,password_hash) VALUES(?,?,?)`, u.ID, u.Email, u.PasswordHash)
	return e
}
func (s *Store) User(ctx context.Context, email string) (u User, e error) {
	e = s.DB.QueryRowContext(ctx, `SELECT id,email,password_hash,disabled FROM users WHERE email=?`, email).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Disabled)
	return
}
func (s *Store) NewSession(ctx context.Context, hash, user string, expires int64) error {
	_, e := s.DB.ExecContext(ctx, `INSERT INTO sessions VALUES(?,?,?)`, hash, user, expires)
	return e
}
func (s *Store) Session(ctx context.Context, hash string) (u User, e error) {
	e = s.DB.QueryRowContext(ctx, `SELECT u.id,u.email,u.disabled FROM users u JOIN sessions s ON s.user_id=u.id WHERE s.token_hash=? AND s.expires_at>? AND u.disabled=0`, hash, time.Now().Unix()).Scan(&u.ID, &u.Email, &u.Disabled)
	return
}
func (s *Store) Logout(ctx context.Context, hash string) error {
	_, e := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash=?`, hash)
	return e
}
func (s *Store) Disable(ctx context.Context, id string) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, `UPDATE users SET disabled=1 WHERE id=?`, id); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, id); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) CreateWorkspace(ctx context.Context, w Workspace) error {
	var err error
	w.AgentKind, err = normalizeAgentKind(w.AgentKind)
	if err != nil {
		return err
	}
	w.StorageKind, err = storagekind.Normalize(w.AgentKind, w.StorageKind)
	if err != nil {
		return err
	}
	snapshot, e := json.Marshal(w.Model)
	if e != nil {
		return e
	}
	_, e = s.DB.ExecContext(ctx, `INSERT INTO workspaces(id,user_id,deployment_id,created_at,model_snapshot,agent_kind,storage_kind) VALUES(?,?,?,?,?,?,?)`, w.ID, w.UserID, w.DeploymentID, w.CreatedAt, string(snapshot), w.AgentKind, w.StorageKind)
	return e
}
func (s *Store) Workspace(ctx context.Context, id, owner string) (w Workspace, e error) {
	var snapshot string
	e = s.DB.QueryRowContext(ctx, `SELECT id,user_id,deployment_id,created_at,model_snapshot,agent_kind,storage_kind FROM workspaces WHERE id=? AND user_id=?`, id, owner).Scan(&w.ID, &w.UserID, &w.DeploymentID, &w.CreatedAt, &snapshot, &w.AgentKind, &w.StorageKind)
	if e == nil && snapshot != "" {
		e = json.Unmarshal([]byte(snapshot), &w.Model)
	}
	return
}
func (s *Store) Workspaces(ctx context.Context, owner string) ([]Workspace, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT id,user_id,deployment_id,created_at,model_snapshot,agent_kind,storage_kind FROM workspaces WHERE user_id=? ORDER BY created_at DESC`, owner)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		var w Workspace
		var snapshot string
		if e = rows.Scan(&w.ID, &w.UserID, &w.DeploymentID, &w.CreatedAt, &snapshot, &w.AgentKind, &w.StorageKind); e != nil {
			return nil, e
		}
		if snapshot != "" {
			if e = json.Unmarshal([]byte(snapshot), &w.Model); e != nil {
				return nil, e
			}
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
func (s *Store) Lease(ctx context.Context, id string) (l Lease, e error) {
	e = s.DB.QueryRowContext(ctx, `SELECT workspace_id,sandbox_id,operation_id,state,last_active,error,broker_generation,broker_expires_at FROM leases WHERE workspace_id=?`, id).Scan(&l.WorkspaceID, &l.SandboxID, &l.OperationID, &l.State, &l.LastActive, &l.Error, &l.BrokerGeneration, &l.BrokerExpiresAt)
	return
}
func (s *Store) SaveLease(ctx context.Context, l Lease) error {
	_, e := s.DB.ExecContext(ctx, `INSERT INTO leases VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(workspace_id) DO UPDATE SET sandbox_id=excluded.sandbox_id,operation_id=excluded.operation_id,state=excluded.state,last_active=excluded.last_active,error=excluded.error,broker_generation=excluded.broker_generation,broker_expires_at=excluded.broker_expires_at`, l.WorkspaceID, l.SandboxID, l.OperationID, l.State, l.LastActive, l.Error, l.BrokerGeneration, l.BrokerExpiresAt)
	return e
}
func (s *Store) Leases(ctx context.Context) ([]Lease, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT workspace_id,sandbox_id,operation_id,state,last_active,error,broker_generation,broker_expires_at FROM leases`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Lease{}
	for rows.Next() {
		var l Lease
		if e = rows.Scan(&l.WorkspaceID, &l.SandboxID, &l.OperationID, &l.State, &l.LastActive, &l.Error, &l.BrokerGeneration, &l.BrokerExpiresAt); e != nil {
			return nil, e
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
func (s *Store) AddMessage(ctx context.Context, w, role, content string) error {
	if role != "user" && role != "assistant" {
		return errors.New("invalid role")
	}
	_, e := s.DB.ExecContext(ctx, `INSERT INTO messages(workspace_id,role,content,created_at) VALUES(?,?,?,?)`, w, role, content, time.Now().Unix())
	return e
}
func (s *Store) Messages(ctx context.Context, w string) ([]Message, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT id,workspace_id,role,content,created_at FROM messages WHERE workspace_id=? ORDER BY id DESC LIMIT 1000`, w)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Message{}
	bytes := 0
	for rows.Next() {
		var m Message
		if e = rows.Scan(&m.ID, &m.WorkspaceID, &m.Role, &m.Content, &m.CreatedAt); e != nil {
			return nil, e
		}
		if len(out) > 0 && bytes+len(m.Content) > 4<<20 {
			break
		}
		bytes += len(m.Content)
		out = append(out, m)
	}
	for left, right := 0, len(out)-1; left < right; left, right = left+1, right-1 {
		out[left], out[right] = out[right], out[left]
	}
	return out, rows.Err()
}

func (s *Store) WorkspaceByID(ctx context.Context, id string) (w Workspace, e error) {
	var snapshot string
	e = s.DB.QueryRowContext(ctx, `SELECT id,user_id,deployment_id,created_at,model_snapshot,agent_kind,storage_kind FROM workspaces WHERE id=?`, id).Scan(&w.ID, &w.UserID, &w.DeploymentID, &w.CreatedAt, &snapshot, &w.AgentKind, &w.StorageKind)
	if e == nil && snapshot != "" {
		e = json.Unmarshal([]byte(snapshot), &w.Model)
	}
	return
}

type Task struct {
	ID           string `json:"id"`
	WorkspaceID  string `json:"workspace_id"`
	State        string `json:"state"`
	CreatedAt    int64  `json:"created_at"`
	Error        string `json:"error,omitempty"`
	ArchiveState string `json:"archive_state"`
	ArchiveError string `json:"archive_error,omitempty"`
}

var ErrTaskActive = errors.New("a task is queued, running or awaiting confirmation in this workspace")

func (s *Store) StartTask(ctx context.Context, t Task) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var active int
	if e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE workspace_id=? AND state IN ('queued','running','unknown')`, t.WorkspaceID).Scan(&active); e != nil {
		return e
	}
	if active > 0 {
		return ErrTaskActive
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO tasks(id,workspace_id,state,created_at,error) VALUES(?,?,?,?,?)`, t.ID, t.WorkspaceID, t.State, t.CreatedAt, t.Error); e != nil {
		return e
	}
	return tx.Commit()
}

func (s *Store) EndTask(ctx context.Context, id, state, reason string) error {
	_, err := s.FinishRun(ctx, id, state, reason, "")
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
func (s *Store) ActiveTasks(ctx context.Context, w string) (bool, error) {
	var n int
	e := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE workspace_id=? AND state IN ('queued','running','unknown')`, w).Scan(&n)
	return n > 0, e
}
func (s *Store) Tasks(ctx context.Context, w string) ([]Task, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT id,workspace_id,state,created_at,error,archive_state,archive_error FROM tasks WHERE workspace_id=? ORDER BY rowid DESC LIMIT 100`, w)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		var t Task
		if e = rows.Scan(&t.ID, &t.WorkspaceID, &t.State, &t.CreatedAt, &t.Error, &t.ArchiveState, &t.ArchiveError); e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) UserEnabled(ctx context.Context, id string) (bool, error) {
	var disabled bool
	e := s.DB.QueryRowContext(ctx, `SELECT disabled FROM users WHERE id=?`, id).Scan(&disabled)
	return !disabled, e
}
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT id,email,disabled FROM users ORDER BY email`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		if e = rows.Scan(&u.ID, &u.Email, &u.Disabled); e != nil {
			return nil, e
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// RecentWorkspace reads one indexed owner row; visiting a portal never scans
// an account's accumulated history.
func (s *Store) RecentWorkspace(ctx context.Context, owner string) (w Workspace, e error) {
	var snapshot string
	e = s.DB.QueryRowContext(ctx, `SELECT id,user_id,deployment_id,created_at,model_snapshot,agent_kind,storage_kind FROM workspaces WHERE user_id=? ORDER BY created_at DESC LIMIT 1`, owner).Scan(&w.ID, &w.UserID, &w.DeploymentID, &w.CreatedAt, &snapshot, &w.AgentKind, &w.StorageKind)
	if e == nil && snapshot != "" {
		e = json.Unmarshal([]byte(snapshot), &w.Model)
	}
	return
}

// EnsureWorkspace serializes first-entry creation in SQLite. Concurrent visits
// reuse the committed row instead of creating multiple billable sandboxes.
func (s *Store) EnsureWorkspace(ctx context.Context, candidate Workspace) (w Workspace, e error) {
	candidate.AgentKind, e = normalizeAgentKind(candidate.AgentKind)
	if e != nil {
		return w, e
	}
	candidate.StorageKind, e = storagekind.Normalize(candidate.AgentKind, candidate.StorageKind)
	if e != nil {
		return w, e
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return w, e
	}
	defer tx.Rollback()
	var snapshot string
	e = tx.QueryRowContext(ctx, `SELECT id,user_id,deployment_id,created_at,model_snapshot,agent_kind,storage_kind FROM workspaces WHERE user_id=? AND agent_kind=? AND storage_kind=? ORDER BY created_at DESC LIMIT 1`, candidate.UserID, candidate.AgentKind, candidate.StorageKind).Scan(&w.ID, &w.UserID, &w.DeploymentID, &w.CreatedAt, &snapshot, &w.AgentKind, &w.StorageKind)
	if e == nil {
		if snapshot != "" {
			e = json.Unmarshal([]byte(snapshot), &w.Model)
		}
		if e != nil {
			return w, e
		}
		return w, tx.Commit()
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return w, e
	}
	data, e := json.Marshal(candidate.Model)
	if e != nil {
		return w, e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO workspaces(id,user_id,deployment_id,created_at,model_snapshot,agent_kind,storage_kind) VALUES(?,?,?,?,?,?,?)`, candidate.ID, candidate.UserID, candidate.DeploymentID, candidate.CreatedAt, string(data), candidate.AgentKind, candidate.StorageKind); e != nil {
		return w, e
	}
	return candidate, tx.Commit()
}

func (s *Store) SetArchive(ctx context.Context, id, state, reason string) error {
	_, e := s.DB.ExecContext(ctx, `UPDATE tasks SET archive_state=?,archive_error=? WHERE id=?`, state, reason, id)
	return e
}
