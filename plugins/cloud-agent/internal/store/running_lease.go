package store

import "context"

// RunningLease takes one SQLite statement snapshot of ownership, account
// enablement, resource state and credential generation for admission.
func (s *Store) RunningLease(ctx context.Context, workspace, owner string) (lease Lease, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT l.workspace_id,l.sandbox_id,l.operation_id,l.state,l.last_active,l.error,l.broker_generation,l.broker_expires_at FROM leases l JOIN workspaces w ON w.id=l.workspace_id JOIN users u ON u.id=w.user_id WHERE w.id=? AND w.user_id=? AND u.disabled=0 AND l.state='running' AND l.sandbox_id<>''`, workspace, owner).Scan(&lease.WorkspaceID, &lease.SandboxID, &lease.OperationID, &lease.State, &lease.LastActive, &lease.Error, &lease.BrokerGeneration, &lease.BrokerExpiresAt)
	return
}
