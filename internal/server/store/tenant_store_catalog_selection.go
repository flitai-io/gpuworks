package store

import (
	"context"

	"gorm.io/gorm"
)

// SetDeploymentCatalogSelection replaces the catalog selection snapshot of
// the tenant's deployment id with to, only while it is still from and the
// deployment is not being deleted: a snapshot an edit or another refresh
// rewrote meanwhile, or a deployment whose deletion began after the caller
// read it, is not written (ErrStateChanged; reading it again tells which).
// The snapshot is the only column it writes; ErrNotFound when the deployment
// is gone or another tenant's.
func (t *TenantStore) SetDeploymentCatalogSelection(a Audit, id uint, from, to string) error {
	return t.s.auditedTx(context.Background(), a, txOn(t.db()), func(tx *gorm.DB, rec *auditTx) error {
		result := t.deployments(t.mark(tx)).Where("id = ? AND template_snapshot = ? AND desired_state <> ?", id, from, DeployDeleting).Update("template_snapshot", to)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			var count int64
			if err := t.deployments(t.mark(tx)).Where("id = ?", id).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return ErrNotFound
			}
			return ErrStateChanged
		}
		obj, err := deploymentAuditObjectTx(tx, id)
		if err != nil {
			return err
		}
		rec.afterCommit(func() { t.s.publishOwned(t.id, "deployment", uintKey(id), "catalog_selection") })
		return rec.ok(obj)
	})
}
