package store

import (
	"context"

	"gorm.io/gorm"
)

// SetDeploymentStateContext is SetDeploymentState on ctx: a request's write
// reaches its write ledger (ADR 0147 decision 3 B).
func (s *Store) SetDeploymentStateContext(ctx context.Context, a Audit, id uint, state DeploymentState) error {
	updates := map[string]any{"desired_state": string(state)}
	if state != DeployActive {
		updates["restart_requested_at"] = nil
	}
	return s.auditedTx(ctx, a, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var current Deployment
		if err := acrossTenants(tx).db.Select("id", "tenant_id", "name", "desired_state").First(&current, id).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return ErrNotFound
			}
			return err
		}
		if state != DeployDeleting && current.State == DeployDeleting {
			return ErrStateChanged
		}
		query := acrossTenants(tx).db.Model(&Deployment{}).Where("id = ?", id)
		if state != DeployDeleting {
			query = query.Where("desired_state <> ?", string(DeployDeleting))
		}
		tenant, result := updateReturningTenant[Deployment](query, updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrStateChanged
		}
		rec.afterCommit(func() { s.publishDeployment(tenant, id, "state:"+string(state)) })
		if current.State == state {
			rec.unchanged()
			return nil
		}
		return rec.ok(DeploymentAuditObject(&current))
	})
}

// DeleteDeploymentContext is DeleteDeployment on ctx: a request's write
// reaches its write ledger (ADR 0147 decision 3 B).
func (s *Store) DeleteDeploymentContext(ctx context.Context, a Audit, id uint) error {
	return s.auditedTx(ctx, a, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		obj, err := deploymentAuditObjectTx(tx, id)
		if err != nil {
			return err
		}
		gone, err := deleteDeploymentTx(tx, id)
		if err != nil {
			return err
		}
		rec.afterCommit(func() { s.publishDeletedDeployment(id, gone) })
		return rec.ok(obj)
	})
}
