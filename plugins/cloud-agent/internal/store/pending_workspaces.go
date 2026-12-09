package store

import (
	"context"
	"encoding/json"
)

// RecoveryWorkspaces walks only the indexed unfinished-task working set.
// The caller retains an in-memory cursor so one unresolved run cannot starve
// later workspaces when the reconciliation deadline is reached.
func (s *Store) RecoveryWorkspaces(ctx context.Context, after string) ([]Workspace, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT t.workspace_id,w.user_id,w.deployment_id,w.created_at,w.model_snapshot,w.agent_kind,w.storage_kind FROM tasks t JOIN workspaces w ON w.id=t.workspace_id WHERE t.state IN ('running','unknown') AND t.workspace_id>? ORDER BY t.workspace_id LIMIT 100`, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		var workspace Workspace
		var snapshot string
		if err = rows.Scan(&workspace.ID, &workspace.UserID, &workspace.DeploymentID, &workspace.CreatedAt, &snapshot, &workspace.AgentKind, &workspace.StorageKind); err != nil {
			return nil, err
		}
		if snapshot != "" {
			if err = json.Unmarshal([]byte(snapshot), &workspace.Model); err != nil {
				return nil, err
			}
		}
		out = append(out, workspace)
	}
	return out, rows.Err()
}
