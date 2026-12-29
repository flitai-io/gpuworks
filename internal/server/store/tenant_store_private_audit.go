package store

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"
)

// ImportUserCatalogAudited merges user-authored specs and records audit events
// for the imported templates in the same transaction.
func (t *TenantStore) ImportUserCatalogAudited(ctx context.Context, by Audit, owner uint, models []InferenceModel, overwrite bool) error {
	return t.s.importUserInferenceCatalogAudited(ctx, by, models, overwrite, "", "", t.CatalogOwner(owner), false)
}

// ImportUserCopyAudited clones a template (shared or private derivative) and
// records the new template's audit event in the same transaction.
func (t *TenantStore) ImportUserCopyAudited(ctx context.Context, by Audit, owner uint, source InferenceModel, models []InferenceModel) error {
	var parent PrivateParent
	for _, spec := range source.Specs {
		if spec.Source != "user" {
			continue
		}
		origin, err := t.PrivateOrigin(owner, spec.ID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if len(source.Specs) != 1 {
			return ErrCommunityReadOnly
		}
		parent.PrivateID = origin.PrivateID
	}
	if parent.PrivateID == 0 {
		return t.ImportUserCatalogAudited(ctx, by, owner, models, false)
	}
	_, err := t.DerivePrivateAudited(ctx, by, owner, models[0], parent)
	return err
}

// DerivePrivateAudited creates a private derivative template and records its
// tenant-scoped audit event in the same transaction.
func (t *TenantStore) DerivePrivateAudited(ctx context.Context, by Audit, owner uint, model InferenceModel, parent PrivateParent) (CopyResult, error) {
	parentID, deploymentID := parent.PrivateID, parent.DeploymentID
	var result CopyResult
	err := t.s.auditedTx(ctx, by, txOn(t.s.db), func(tx *gorm.DB, rec *auditTx) error {
		var origin PrivateOrigin
		switch {
		case parentID != 0 && deploymentID == 0:
			var parent PrivateOrigin
			if err := t.mark(tx).Where("tenant_id = ?", t.id).Where("owner_account_id = ? AND private_id = ?", owner, parentID).Take(&parent).Error; err != nil {
				return err
			}
			origin.LocalReleaseID, origin.ParentID = parent.LocalReleaseID, &parentID
		case deploymentID != 0 && parentID == 0:
			pinned, err := t.deploymentProvenance(tx, owner, deploymentID)
			if err != nil {
				return err
			}
			if pinned == nil {
				return ErrNotFound
			}
			var dep Deployment
			if err = t.deployments(t.mark(tx)).Where("id = ?", deploymentID).First(&dep).Error; err != nil {
				return err
			}
			if dep.State != DeployActive || parent.SaveKey != DeploymentSaveKey(&dep, pinned) {
				return ErrCommunityConflict
			}
			origin.LocalReleaseID, origin.ParentID = pinned.LocalReleaseID, pinned.PrivateID
		default:
			return ErrNotFound
		}
		var err error
		result, err = t.insertDerived(tx, owner, model, origin)
		if err != nil {
			return err
		}
		tid := result.TemplateID
		rec.afterCommit(func() { t.s.publishTemplate(t.id, tid) })
		return rec.ok(PrivateInferenceTemplateAuditObject(&InferenceModel{ID: tid, ModelID: strings.ToLower(strings.TrimSpace(model.ModelID))}))
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrNotFound
	}
	return result, err
}

// DeleteUserSpecAudited retires one user-authored spec and records its audit
// event in the same transaction.
func (t *TenantStore) DeleteUserSpecAudited(ctx context.Context, by Audit, owner uint, modelID, specName string, keepTemplate bool) (bool, error) {
	return t.s.deleteUserSpecAudited(ctx, by, modelID, specName, t.CatalogOwner(owner), keepTemplate)
}

// DeleteUserTemplateAudited deletes a user template and its specs and records
// its audit event in the same transaction.
func (t *TenantStore) DeleteUserTemplateAudited(ctx context.Context, by Audit, owner uint, modelID string) error {
	return t.s.deleteUserTemplateAudited(ctx, by, modelID, t.CatalogOwner(owner))
}
