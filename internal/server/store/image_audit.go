package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// ImageUpsertItem pairs one image series and version for atomic audited import.
type ImageUpsertItem struct {
	Series  *ImageSeries
	Version *Image
}

// DeleteImageAudited deletes one custom/community image version and records
// its audit event in the same transaction.
func (s *Store) DeleteImageAudited(ctx context.Context, by Audit, id uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var image Image
		if err := tx.First(&image, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if !deletableImageSource(image.Source) {
			return fmt.Errorf("%w: official image versions cannot be deleted", ErrCatalogManaged)
		}
		if err := deleteImageTx(tx, &image); err != nil {
			return err
		}
		ref := image.ImageRef
		rec.afterCommit(func() { s.Bus.PublishChange("image", ref, "deleted") })
		return rec.ok(ImageAuditObject(&image))
	})
}

// deleteImageTx deletes the row of image with its node rows, and its series
// when this was the last version. An image something refers to is refused
// (*InUseError).
func deleteImageTx(tx *gorm.DB, image *Image) error {
	kinds, err := imageReferenceKinds(tx, []string{image.ImageRef})
	if err != nil {
		return err
	}
	if refused := imageInUse(kinds); refused != nil {
		return refused
	}
	if err := tx.Where("image_version_id = ?", image.ID).Delete(&ImageNode{}).Error; err != nil {
		return err
	}
	if err := deleteSavedImagesTx(tx, []uint{image.ID}); err != nil {
		return err
	}
	if err := tx.Delete(&Image{}, image.ID).Error; err != nil {
		return err
	}
	var remaining int64
	if err := tx.Model(&Image{}).Where("series_id = ?", image.SeriesID).Count(&remaining).Error; err != nil {
		return err
	}
	if remaining > 0 {
		return nil
	}
	return tx.Delete(&ImageSeries{}, image.SeriesID).Error
}

// DeleteImageSeriesAudited deletes a custom/community image series and all its
// versions and records its audit event in the same transaction.
func (s *Store) DeleteImageSeriesAudited(ctx context.Context, by Audit, id uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var series ImageSeries
		if err := tx.First(&series, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if !deletableImageSource(series.Source) {
			return fmt.Errorf("%w: official image series cannot be deleted", ErrCatalogManaged)
		}
		var versions []Image
		if err := tx.Where("series_id = ?", id).Order("id").Find(&versions).Error; err != nil {
			return err
		}
		refs := make([]string, 0, len(versions))
		ids := make([]uint, 0, len(versions))
		for _, image := range versions {
			refs = append(refs, image.ImageRef)
			ids = append(ids, image.ID)
		}
		kinds, err := imageReferenceKinds(tx, refs)
		if err != nil {
			return err
		}
		if refused := imageInUse(kinds); refused != nil {
			return refused
		}
		if len(ids) > 0 {
			if err := tx.Where("image_version_id IN ?", ids).Delete(&ImageNode{}).Error; err != nil {
				return err
			}
			if err := deleteSavedImagesTx(tx, ids); err != nil {
				return err
			}
			if err := tx.Where("series_id = ?", id).Delete(&Image{}).Error; err != nil {
				return err
			}
		}
		result := tx.Delete(&ImageSeries{}, id)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrNotFound
		}
		name := series.Name
		rec.afterCommit(func() { s.Bus.PublishChange("image", name, "series_deleted") })
		return rec.ok(ImageSeriesAuditObject(&series))
	})
}

// SetImageSeriesEnabledAudited updates an image series's enabled state and
// records its audit event atomically; a no-op marks unchanged.
func (s *Store) SetImageSeriesEnabledAudited(ctx context.Context, by Audit, id uint, enabled bool) (*ImageSeries, error) {
	var row ImageSeries
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if row.Enabled == enabled {
			rec.unchanged()
			return nil
		}
		if err := tx.Model(&ImageSeries{}).Where("id = ?", id).Update("enabled", enabled).Error; err != nil {
			return err
		}
		if err := tx.First(&row, id).Error; err != nil {
			return err
		}
		name := row.Name
		rec.afterCommit(func() { s.Bus.PublishChange("image", name, "series_enabled") })
		return rec.ok(ImageSeriesAuditObject(&row))
	})
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// UpdateImageSeriesCommonAudited updates an image series's common args/env and
// records its audit event atomically; a no-op marks unchanged.
func (s *Store) UpdateImageSeriesCommonAudited(ctx context.Context, by Audit, id uint, commonArgs, commonEnv string) (*ImageSeries, error) {
	var row ImageSeries
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if row.CommonArgs == commonArgs && row.CommonEnv == commonEnv {
			rec.unchanged()
			return nil
		}
		if err := tx.Model(&ImageSeries{}).Where("id = ?", id).Updates(map[string]any{
			"common_args": commonArgs, "common_env": commonEnv,
		}).Error; err != nil {
			return err
		}
		if err := tx.First(&row, id).Error; err != nil {
			return err
		}
		name := row.Name
		rec.afterCommit(func() { s.Bus.PublishChange("image", name, "series_common_updated") })
		return rec.ok(ImageSeriesAuditObject(&row))
	})
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// PatchImageVersionAudited updates an image version's registry sources and/or
// enabled flag in a single audited transaction. A no-op marks unchanged.
func (s *Store) PatchImageVersionAudited(ctx context.Context, by Audit, id uint, sources *string, enabled *bool) (*Image, error) {
	var row Image
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		updates := map[string]any{}
		sourcesChanged := false
		enabledChanged := false
		if sources != nil && row.RegistrySources != *sources {
			updates["registry_sources"] = *sources
			sourcesChanged = true
		}
		if enabled != nil && row.Enabled != *enabled {
			updates["enabled"] = *enabled
			enabledChanged = true
		}
		if len(updates) == 0 {
			rec.unchanged()
			return nil
		}
		if err := tx.Model(&Image{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.First(&row, id).Error; err != nil {
			return err
		}
		ref := row.ImageRef
		rec.afterCommit(func() {
			if sourcesChanged {
				s.Bus.PublishChange("image", ref, "runspec_updated")
			}
			if enabledChanged {
				s.Bus.PublishChange("image", ref, "enabled")
			}
		})
		return rec.ok(ImageAuditObject(&row))
	})
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// UpsertImageInputsAudited imports custom/community image series and versions
// atomically in one audited transaction, recording an event per image version.
func (s *Store) UpsertImageInputsAudited(ctx context.Context, by Audit, items []ImageUpsertItem) ([]*Image, error) {
	var out []*Image
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		out = make([]*Image, 0, len(items))
		for _, item := range items {
			series, createdSeries, err := upsertImageSeriesTx(tx, item.Series)
			if err != nil {
				return err
			}
			seriesName := series.Name
			reason := "series_updated"
			if createdSeries {
				reason = "series_created"
			}
			rec.afterCommit(func() { s.Bus.PublishChange("image", seriesName, reason) })
			if err := item.Version.BindCatalogSeries(series); err != nil {
				return err
			}
			img, createdImg, err := upsertImageTx(tx, item.Version, false)
			if err != nil {
				return err
			}
			imgRef := img.ImageRef
			imgReason := "updated"
			if createdImg {
				imgReason = "created"
			}
			rec.afterCommit(func() { s.Bus.PublishChange("image", imgRef, imgReason) })
			if err := rec.ok(ImageAuditObject(img)); err != nil {
				return err
			}
			out = append(out, img)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RegisterLocalImageAudited creates missing catalog rows for a node-local
// runtime image and records its audit event in the same transaction.
func (s *Store) RegisterLocalImageAudited(ctx context.Context, by Audit, nodeID, expectedID uint, defaults ImageSeries, version Image, observation *proto.ImagePresence) (*ImageSeries, uint, error) {
	var series ImageSeries
	var image Image
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var createdSeries, createdVersion bool
		err := tx.Where("image_ref = ?", version.ImageRef).First(&image).Error
		switch {
		case err == nil:
			if image.Source != "custom" || (expectedID != 0 && expectedID != image.ID) {
				return ErrLocalImageCatalogConflict
			}
			if err := tx.First(&series, image.SeriesID).Error; err != nil {
				return err
			}
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		case expectedID != 0:
			return ErrLocalImageCatalogConflict
		default:
			result := tx.Where("name = ?", defaults.Name).Attrs(defaults).FirstOrCreate(&series)
			if result.Error != nil {
				return result.Error
			}
			createdSeries = result.RowsAffected != 0
			if err := bindLocalSeries(&version, &series); err != nil {
				return err
			}
			if err := tx.Create(&version).Error; err != nil {
				return err
			}
			createdVersion = true
			image = version
		}
		if observation != nil {
			obs := *observation
			obs.ImageRef = image.ImageRef
			if err := reconcileImagePresence(tx, nodeID, []proto.ImagePresence{obs}); err != nil {
				return err
			}
		}
		sName, imgRef, imgID, hasObs := series.Name, image.ImageRef, image.ID, observation != nil
		rec.afterCommit(func() {
			if createdSeries {
				s.Bus.PublishChange("image", sName, "series_created")
			}
			if createdVersion {
				s.Bus.PublishChange("image", imgRef, "created")
			}
			if hasObs {
				s.Bus.PublishChange("image", uintKey(imgID), "node")
			}
		})
		return rec.ok(ImageAuditObject(&image))
	})
	if err != nil {
		return nil, 0, err
	}
	return &series, image.ID, nil
}

// ImportOfficialImageCatalogAudited runs an official image catalog manifest
// import and updates SettingOfficialCatalogs in one atomic audited transaction.
func (s *Store) ImportOfficialImageCatalogAudited(ctx context.Context, by Audit, apply func(repo *ImageCatalogRepo) (catalogVersion string, uploaded bool, date string, err error)) error {
	officialCatalogsMu.Lock()
	defer officialCatalogsMu.Unlock()
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		repo := &ImageCatalogRepo{st: s, tx: tx, rec: rec}
		catalogVersion, uploaded, date, err := apply(repo)
		if err != nil {
			return err
		}
		var state OfficialCatalogState
		var row Setting
		if err := tx.Where("key = ?", string(SettingOfficialCatalogs)).First(&row).Error; err == nil {
			if raw := strings.TrimSpace(row.Value); raw != "" {
				if decoded, decErr := decodeOfficialCatalogState(raw); decErr == nil {
					state = decoded
				}
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("read official catalogs state: %w", err)
		}
		state.ImageCatalogVersion = strings.TrimSpace(catalogVersion)
		state.ImageCatalogUploaded = uploaded
		state.ImageCatalogDate = date
		encoded, err := json.Marshal(state)
		if err != nil {
			return err
		}
		st := Setting{Key: string(SettingOfficialCatalogs), Value: string(encoded), UpdatedAt: time.Now().UTC()}
		if err := tx.Save(&st).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.Bus.PublishChange("setting", string(SettingOfficialCatalogs), "updated") })
		return rec.ok(SettingAuditObject(SettingOfficialCatalogs))
	})
}
