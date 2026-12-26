package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

// ReconcileInferenceCatalogKeepingAudited replaces the upstream inference
// template catalog and records one catalog-level audit event in the same
// transaction.
func (s *Store) ReconcileInferenceCatalogKeepingAudited(ctx context.Context, by Audit, models []InferenceModel, keep []InferenceCatalogKeep) error {
	if len(models) == 0 {
		return errors.New("inference catalog is empty")
	}
	kept := catalogKeep{}
	for _, item := range keep {
		modelID := strings.ToLower(strings.TrimSpace(item.ModelID))
		if modelID == "" {
			continue
		}
		if kept[modelID] == nil {
			kept[modelID] = map[string]struct{}{}
		}
		if spec := strings.TrimSpace(item.Spec); spec != "" {
			kept[modelID][spec] = struct{}{}
		}
	}
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := reconcileInferenceCatalog(tx, models, true, kept); err != nil {
			return err
		}
		rec.afterCommit(func() { s.Bus.PublishChange(InferenceTemplateTopic, InferenceTemplatesAll, "") })
		return rec.ok(AuditObject{})
	})
}

// ImportOnlineInferenceSpecAudited merges one online spec (and any missing
// component models) into the shared catalog and records an audit event for the
// selected template in the same transaction.
func (s *Store) ImportOnlineInferenceSpecAudited(ctx context.Context, by Audit, models []InferenceModel, overwrite bool, channel, version string) error {
	if channel == "" || version == "" || len(models) == 0 || len(models[0].Specs) != 1 {
		return errors.New("online import requires a channel, a version and one selected spec")
	}
	return s.importUserInferenceCatalogAudited(ctx, by, models, overwrite, channel, version, CatalogOwner{}, true)
}

func (s *Store) importUserInferenceCatalogAudited(ctx context.Context, by Audit, models []InferenceModel, overwrite bool, channel, version string, owner CatalogOwner, singleTarget bool) error {
	if len(models) == 0 {
		return errors.New("inference catalog is empty")
	}
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		writeModels := models[:0]
		for i := range models {
			models[i].ModelID = strings.ToLower(strings.TrimSpace(models[i].ModelID))
			if strings.EqualFold(strings.TrimSpace(models[i].Source), CommunitySpecSource) {
				return ErrCommunityReadOnly
			}
			models[i].Source = "user"
			for specIndex := range models[i].Specs {
				if strings.EqualFold(strings.TrimSpace(models[i].Specs[specIndex].Source), CommunitySpecSource) {
					return ErrCommunityReadOnly
				}
				models[i].Specs[specIndex].Source = "user"
				models[i].Specs[specIndex].CatalogChannel = channel
				models[i].Specs[specIndex].CatalogVersion = version
				if models[i].Specs[specIndex].PackageDigest == "" {
					models[i].Specs[specIndex].PackageDigest = models[i].PackageDigest
				}
			}
			var existing InferenceModel
			err := tx.Preload("Specs").Where("model_id = ?", models[i].ModelID).First(&existing).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				writeModels = append(writeModels, models[i])
				continue
			}
			if err != nil {
				return err
			}
			if err := owner.allowEdit(tx, existing, models[i]); err != nil {
				return err
			}
			if len(models[i].Specs) == 0 {
				continue
			}
			incoming := make(map[string]*InferenceSpecRow, len(models[i].Specs))
			for j := range models[i].Specs {
				spec := &models[i].Specs[j]
				normalizeInferenceSpec(spec)
				incoming[spec.Name] = spec
			}
			for _, spec := range existing.Specs {
				if _, collision := incoming[spec.Name]; spec.Source == CommunitySpecSource && collision {
					return ErrCommunityReadOnly
				}
				if spec.Source == "user" {
					replacement, collision := incoming[spec.Name]
					samePublication := channel != "" && spec.CatalogChannel == channel && spec.CatalogVersion == version && spec.PackageDigest == models[i].PackageDigest
					if collision && channel == "" && overwrite {
						preserveUneditedOrigin(replacement, spec)
					}
					if collision && !overwrite && !samePublication {
						return fmt.Errorf("%w: %s/%s", ErrInferenceCatalogConflict, existing.ModelID, spec.Name)
					}
				}
			}
			preserved := make([]InferenceSpecRow, 0, len(existing.Specs)+len(models[i].Specs))
			for _, spec := range existing.Specs {
				_, replacedUserSpec := incoming[spec.Name]
				if spec.Source == "user" && !replacedUserSpec {
					spec.ID = 0
					preserved = append(preserved, spec)
				}
			}
			models[i].Specs = append(preserved, models[i].Specs...)
			if existing.Source == "upstream" || existing.Source == CommunitySpecSource || channel != "" {
				models[i].DisplayTitle = existing.DisplayTitle
				models[i].ParameterCount = existing.ParameterCount
				models[i].Architecture = existing.Architecture
				models[i].ReadmeZHCN = existing.ReadmeZHCN
				models[i].ReadmeEN = existing.ReadmeEN
				models[i].PackageDigest = existing.PackageDigest
				models[i].ContextLength = existing.ContextLength
				models[i].ReleaseDate = existing.ReleaseDate
				models[i].Unsupported = existing.Unsupported
				models[i].InputModalities = existing.InputModalities
				models[i].ModelConfig = existing.ModelConfig
				models[i].KVBytesPerToken = existing.KVBytesPerToken
				if existing.Source == "upstream" {
					models[i].Source = "upstream"
				}
			}
			writeModels = append(writeModels, models[i])
		}
		written := writeModels
		if err := reconcileInferenceCatalog(tx, written, false, nil); err != nil {
			return err
		}
		if err := owner.refreshOrigins(tx, written); err != nil {
			return err
		}
		tenants := make([]TenantID, len(written))
		for i, model := range written {
			var err error
			if tenants[i], err = owner.templateTenant(tx, model.ID); err != nil {
				return err
			}
		}
		copied := append([]InferenceModel(nil), written...)
		rec.afterCommit(func() {
			for i, model := range copied {
				s.publishTemplate(tenants[i], model.ID)
			}
		})
		if len(written) == 0 {
			rec.unchanged()
			return nil
		}
		// Copy the persisted ID back to caller slice for ImportOnlineInferenceSpec.
		if singleTarget {
			models[0].ID = written[0].ID
			return rec.ok(templateAuditObject(&written[0], tenants[0]))
		}
		for i := range written {
			if err := rec.ok(templateAuditObject(&written[i], tenants[i])); err != nil {
				return err
			}
		}
		return nil
	})
}

func templateAuditObject(m *InferenceModel, privateTenant TenantID) AuditObject {
	if privateTenant != 0 {
		return PrivateInferenceTemplateAuditObject(m)
	}
	return InferenceTemplateAuditObject(m)
}

func (s *Store) deleteUserSpecAudited(ctx context.Context, by Audit, modelID, specName string, owner CatalogOwner, keepTemplate bool) (modelDeleted bool, err error) {
	modelID = strings.ToLower(strings.TrimSpace(modelID))
	specName = strings.TrimSpace(specName)
	if modelID == "" || specName == "" {
		return false, errors.New("model_id and spec are required")
	}
	err = s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var model InferenceModel
		if err := tx.Preload("Specs").Where("model_id = ?", modelID).First(&model).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := owner.check(tx, model.ID); err != nil {
			return err
		}
		tenant, err := owner.templateTenant(tx, model.ID)
		if err != nil {
			return err
		}
		target := -1
		for i := range model.Specs {
			if model.Specs[i].Source == CommunitySpecSource && model.Specs[i].Name == specName {
				return ErrCommunityReadOnly
			}
			if model.Specs[i].Source == "user" && model.Specs[i].Name == specName {
				target = i
				break
			}
		}
		if target < 0 {
			return ErrInferenceSpecNotFound
		}
		retired, err := retiredCommunitySpecs(tx, model.ID)
		if err != nil {
			return err
		}
		left := len(model.Specs) - 1 - int(retired)
		if keepTemplate && left == 0 {
			return ErrStateChanged
		}
		if err := refusePinnedInferenceTemplate(tx, model.ID, specName); err != nil {
			return err
		}
		if err := tx.Delete(&InferenceSpecRow{}, model.Specs[target].ID).Error; err != nil {
			return err
		}
		if err := owner.releaseOrigins(tx, model.ID, model.Specs[target].ID); err != nil {
			return err
		}
		if left == 0 && !(retired > 0 && model.Source != "user") {
			if model.Source != "user" {
				return fmt.Errorf("model %s would be left without specs", model.ModelID)
			}
			if err := refusePinnedInferenceTemplate(tx, model.ID, ""); err != nil {
				return err
			}
			if err := refuseDanglingComponentReference(tx, model.ID, model.ModelID); err != nil {
				return err
			}
			modelDeleted = true
			if err := dropUserModel(tx, model.ID); err != nil {
				return err
			}
		}
		return rec.ok(templateAuditObject(&model, tenant))
	})
	return modelDeleted, err
}

func (s *Store) deleteUserTemplateAudited(ctx context.Context, by Audit, modelID string, owner CatalogOwner) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var model InferenceModel
		err := tx.Where("model_id = ? AND source = ?", strings.ToLower(strings.TrimSpace(modelID)), "user").First(&model).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := owner.check(tx, model.ID); err != nil {
			return err
		}
		tenant, err := owner.templateTenant(tx, model.ID)
		if err != nil {
			return err
		}
		if err := refusePinnedInferenceTemplate(tx, model.ID, ""); err != nil {
			return err
		}
		if err := refuseDanglingComponentReference(tx, model.ID, model.ModelID); err != nil {
			return err
		}
		if err := owner.releaseOrigins(tx, model.ID, 0); err != nil {
			return err
		}
		if err := tx.Where("model_id = ? AND source = ?", model.ID, "user").Delete(&InferenceSpecRow{}).Error; err != nil {
			return err
		}
		var remaining int64
		if err := tx.Model(&InferenceSpecRow{}).Where("model_id = ?", model.ID).Count(&remaining).Error; err != nil {
			return err
		}
		retired, err := retiredCommunitySpecs(tx, model.ID)
		if err != nil {
			return err
		}
		if remaining != retired {
			return messages.WrapProductError(messages.ErrorInferenceTemplateMixedSources,
				fmt.Sprintf("template %s contains non-user specs and cannot be deleted as a whole", model.ModelID),
				map[string]any{"model": model.ModelID}, ErrInferenceTemplateMixedSources)
		}
		if err := dropUserModel(tx, model.ID); err != nil {
			return err
		}
		mid := model.ID
		rec.afterCommit(func() { s.publishTemplate(tenant, mid) })
		return rec.ok(templateAuditObject(&model, tenant))
	})
}
