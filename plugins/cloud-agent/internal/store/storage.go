package store

import (
	"context"
	"encoding/json"

	"gpuworks.ai/cloud-agent/internal/storagekind"
)

const StoragePVC = storagekind.PVC
const StorageRootfsPause = storagekind.RootfsPause

func DefaultStorageKind(agent string) string { return storagekind.Default(agent) }

// EnsureStorageSchema preserves every existing workspace's PVC identity, even
// Hermes rows. Changing defaults never migrates a home or reinterprets a lease.
func (s *Store) EnsureStorageSchema(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var applied int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_version WHERE version=8`).Scan(&applied); err != nil {
		return err
	}
	if applied != 0 {
		return tx.Commit()
	}
	statements := []string{
		`ALTER TABLE workspaces ADD COLUMN storage_kind TEXT NOT NULL DEFAULT 'cube-pvc-v1' CHECK(storage_kind IN ('cube-pvc-v1','cube-rootfs-pause-v1'))`,
		`CREATE INDEX workspace_owner_agent_storage ON workspaces(user_id,agent_kind,storage_kind,created_at)`,
		`CREATE TRIGGER workspace_storage_immutable BEFORE UPDATE OF storage_kind ON workspaces WHEN NEW.storage_kind != OLD.storage_kind BEGIN SELECT RAISE(ABORT,'workspace storage is immutable'); END`,
		`INSERT INTO schema_version VALUES(8)`,
	}
	for _, statement := range statements {
		if _, err = tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RecentAgentStorageWorkspace never selects an old PVC home for the new rootfs
// default. Old workspaces remain individually addressable and listed unchanged.
func (s *Store) RecentAgentStorageWorkspace(ctx context.Context, owner, agent, kind string) (w Workspace, err error) {
	agent, err = normalizeAgentKind(agent)
	if err != nil {
		return w, err
	}
	kind, err = storagekind.Normalize(agent, kind)
	if err != nil {
		return w, err
	}
	var snapshot string
	err = s.DB.QueryRowContext(ctx, `SELECT id,user_id,deployment_id,created_at,model_snapshot,agent_kind,storage_kind FROM workspaces WHERE user_id=? AND agent_kind=? AND storage_kind=? ORDER BY created_at DESC LIMIT 1`, owner, agent, kind).Scan(&w.ID, &w.UserID, &w.DeploymentID, &w.CreatedAt, &snapshot, &w.AgentKind, &w.StorageKind)
	if err == nil && snapshot != "" {
		err = json.Unmarshal([]byte(snapshot), &w.Model)
	}
	return w, err
}
