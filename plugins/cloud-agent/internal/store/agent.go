package store

import (
	"context"
	"encoding/json"
	"errors"
)

func normalizeAgentKind(kind string) (string, error) {
	// Empty belongs to callers written before multiple Agent support. Defaults
	// for new user workspaces are selected by the portal, never by the database.
	if kind == "" {
		kind = "openclaw"
	}
	if kind != "openclaw" && kind != "hermes" {
		return "", errors.New("unsupported Agent kind")
	}
	return kind, nil
}

// RecentAgentWorkspace keeps native transcript owners distinct when the
// administrator changes the default for new sessions.
func (s *Store) RecentAgentWorkspace(ctx context.Context, owner, kind string) (w Workspace, err error) {
	kind, err = normalizeAgentKind(kind)
	if err != nil {
		return w, err
	}
	var snapshot string
	err = s.DB.QueryRowContext(ctx, `SELECT id,user_id,deployment_id,created_at,model_snapshot,agent_kind,storage_kind FROM workspaces WHERE user_id=? AND agent_kind=? ORDER BY created_at DESC LIMIT 1`, owner, kind).Scan(&w.ID, &w.UserID, &w.DeploymentID, &w.CreatedAt, &snapshot, &w.AgentKind, &w.StorageKind)
	if err == nil && snapshot != "" {
		err = json.Unmarshal([]byte(snapshot), &w.Model)
	}
	return
}

// EnsureAgentSchema preserves the identity of existing native conversations.
// A changed administrator default must never reinterpret an OpenClaw volume
// as a Hermes profile. Workspace Agent identity is immutable after creation.
func (s *Store) EnsureAgentSchema(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var applied int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_version WHERE version=7`).Scan(&applied); err != nil {
		return err
	}
	if applied != 0 {
		return tx.Commit()
	}
	if _, err = tx.ExecContext(ctx, `ALTER TABLE workspaces ADD COLUMN agent_kind TEXT NOT NULL DEFAULT 'openclaw' CHECK(agent_kind IN ('openclaw','hermes'))`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `CREATE INDEX workspace_owner_agent ON workspaces(user_id,agent_kind,created_at)`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO schema_version VALUES(7)`); err != nil {
		return err
	}
	return tx.Commit()
}
