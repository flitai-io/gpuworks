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
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// RequestCacheOperationsAudited persists explicit cache operations for a
// storage and records its audit event in the same transaction.
func (s *Store) RequestCacheOperationsAudited(ctx context.Context, by Audit, storageID uint, nodeIDs []uint, mode string, explicit bool) error {
	if mode != "trim" && mode != "clear" {
		return fmt.Errorf("invalid cache operation %q", mode)
	}
	if len(nodeIDs) == 0 {
		return errors.New("cache operation requires nodes")
	}
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var storage Storage
		if err := tx.First(&storage, storageID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := requestCacheOperationsTx(tx, storageID, nodeIDs, mode, explicit, false); err != nil {
			return err
		}
		rec.afterCommit(func() {
			if s.Bus != nil {
				s.Bus.PublishChange(StorageCacheTopic, uintKey(storageID), "requested")
			}
		})
		return rec.ok(StorageAuditObject(&storage))
	})
}

// ErrStorageControlPlaneNameInvalid reports an invalid control plane name.
var ErrStorageControlPlaneNameInvalid = errors.New("control plane name must be 1-64 characters")

// ErrStorageReserveFreeInvalid reports a negative reserve_free_bytes value.
var ErrStorageReserveFreeInvalid = errors.New("reserve_free_bytes must be non-negative")

// PatchStorageSettingsAudited updates control_plane_name and/or
// reserve_free_bytes in one transaction together with an audit event per
// changed setting. Unchanged requests record no event.
func (s *Store) PatchStorageSettingsAudited(ctx context.Context, by Audit, controlPlaneName *string, reserveFreeBytes *int64) (ControlPlaneIdentity, StoragePolicy, error) {
	controlPlaneMu.Lock()
	defer controlPlaneMu.Unlock()

	var trimmedName string
	if controlPlaneName != nil {
		trimmedName = strings.TrimSpace(*controlPlaneName)
		if trimmedName == "" || len(trimmedName) > 64 {
			return ControlPlaneIdentity{}, StoragePolicy{}, ErrStorageControlPlaneNameInvalid
		}
	}
	if reserveFreeBytes != nil && *reserveFreeBytes < 0 {
		return ControlPlaneIdentity{}, StoragePolicy{}, ErrStorageReserveFreeInvalid
	}

	var identity ControlPlaneIdentity
	var policy StoragePolicy
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var cpSetting Setting
		cpFound := true
		if err := tx.First(&cpSetting, "key = ?", string(SettingControlPlane)).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			cpFound = false
		} else if err != nil {
			return err
		}
		cpCreated := false
		if cpFound {
			var err error
			identity, err = decodeControlPlaneIdentity(cpSetting.Value)
			if err != nil {
				cpFound = false
			}
		}
		if !cpFound {
			identity.ID = auth.NewUUID()
			identity.Name = "gpuworks-" + identity.ID[:8]
			cpCreated = true
		}

		var polSetting Setting
		if err := tx.First(&polSetting, "key = ?", string(SettingStoragePolicy)).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if polSetting.Value != "" {
			policy, _ = decodeStoragePolicy(polSetting.Value)
		}

		var changed []AuditObject
		now := time.Now().UTC()
		if controlPlaneName != nil && identity.Name != trimmedName {
			identity.Name = trimmedName
			b, err := json.Marshal(identity)
			if err != nil {
				return err
			}
			if err := tx.Save(&Setting{Key: string(SettingControlPlane), Value: string(b), UpdatedAt: now}).Error; err != nil {
				return err
			}
			cpCreated = false
			changed = append(changed, SettingAuditObject(SettingControlPlane))
			rec.afterCommit(func() { s.Bus.PublishChange("setting", string(SettingControlPlane), "updated") })
		}
		if reserveFreeBytes != nil && policy.ReserveFreeBytes != *reserveFreeBytes {
			policy.ReserveFreeBytes = *reserveFreeBytes
			b, err := json.Marshal(policy)
			if err != nil {
				return err
			}
			if err := tx.Save(&Setting{Key: string(SettingStoragePolicy), Value: string(b), UpdatedAt: now}).Error; err != nil {
				return err
			}
			changed = append(changed, SettingAuditObject(SettingStoragePolicy))
			rec.afterCommit(func() { s.Bus.PublishChange("setting", string(SettingStoragePolicy), "updated") })
		}
		if len(changed) == 0 {
			rec.unchanged()
			return nil
		}
		if cpCreated {
			b, err := json.Marshal(identity)
			if err != nil {
				return err
			}
			if err := tx.Save(&Setting{Key: string(SettingControlPlane), Value: string(b), UpdatedAt: now}).Error; err != nil {
				return err
			}
			rec.afterCommit(func() { s.Bus.PublishChange("setting", string(SettingControlPlane), "updated") })
		}
		return rec.ok(changed...)
	})
	if err != nil {
		return ControlPlaneIdentity{}, StoragePolicy{}, err
	}
	return identity, policy, nil
}

type plannedScanUpdate struct {
	id      uint
	state   string
	message string
	size    int64
}

// ApplyStorageScanAudited reconciles a shared storage's model files with a
// scan page and records its audit event in the same transaction. Any remote
// confirmation checks (seen.Gone) run before the write transaction opens.
func (s *Store) ApplyStorageScanAudited(ctx context.Context, by Audit, storageID uint, seen ScanSighting) (ScanChanges, error) {
	var out ScanChanges
	var rows []ModelFile
	if err := s.db.Where("storage_id = ? AND node_id = 0 AND state IN ?", storageID,
		[]string{proto.MFPresent, proto.MFMissing}).Find(&rows).Error; err != nil {
		return out, err
	}
	var planned []plannedScanUpdate
	for _, mf := range rows {
		if seen.Covers == nil || !seen.Covers(mf.Path) || seen.Unsure[mf.Path] || seen.notEntered(mf.Path) {
			continue
		}
		size, found := seen.Found[mf.Path]
		switch {
		case !found && mf.State == proto.MFPresent:
			if seen.Gone == nil || !seen.Gone(mf.Path) {
				continue
			}
			planned = append(planned, plannedScanUpdate{id: mf.ID, state: proto.MFMissing, message: MessageMissingInStorage})
			out.Missing++
		case found && mf.State == proto.MFMissing:
			planned = append(planned, plannedScanUpdate{id: mf.ID, state: proto.MFPresent, size: size})
			out.Restored++
		case found && size > 0 && size != mf.SizeBytes:
			planned = append(planned, plannedScanUpdate{id: mf.ID, state: proto.MFPresent, size: size})
			out.Resized++
		}
	}
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var storage Storage
		if err := tx.First(&storage, storageID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		for _, upd := range planned {
			updates := map[string]any{"state": upd.state, "message": upd.message}
			if upd.size > 0 {
				updates["size_bytes"], updates["downloaded"] = upd.size, upd.size
			}
			res := tx.Model(&ModelFile{}).Where("id = ? AND state IN ?", upd.id, []string{proto.MFPresent, proto.MFMissing}).Updates(updates)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				fileID, state := upd.id, upd.state
				rec.afterCommit(func() { s.publishModelFile(fileID, state) })
			}
		}
		return rec.ok(StorageAuditObject(&storage))
	})
	if err != nil {
		return ScanChanges{}, err
	}
	return out, nil
}

// StorageImportConflictError reports that the model is already imported from a
// different path on the same storage.
type StorageImportConflictError struct {
	ExistingPath string
}

func (e *StorageImportConflictError) Error() string {
	return "this model is already imported from " + e.ExistingPath
}

// StorageImportWrite describes one model directory import into a shared
// storage.
type StorageImportWrite struct {
	ExistingModelID uint
	NewModel        *Model
	KeepExisting    bool
	RelPath         string
	Revision        string
	SizeBytes       int64
}

// ImportStorageModel is ImportStorageModelAudited without recording an audit
// event (for internal callers and unit tests).
func (s *Store) ImportStorageModel(storageID uint, w StorageImportWrite) (uint, bool, error) {
	return s.importStorageModel(context.Background(), nil, storageID, w)
}

// ImportStorageModelAudited persists a scanned model directory (creating or
// updating the model row when needed and upserting the shared ModelFile) and
// records the storage audit event in the same transaction.
func (s *Store) ImportStorageModelAudited(ctx context.Context, by Audit, storageID uint, w StorageImportWrite) (uint, bool, error) {
	return s.importStorageModel(ctx, &by, storageID, w)
}

func (s *Store) importStorageModel(ctx context.Context, by *Audit, storageID uint, w StorageImportWrite) (modelID uint, created bool, err error) {
	if w.ExistingModelID != 0 {
		ref := s.resolveRef(FileRef{ModelID: w.ExistingModelID, StorageID: storageID})
		release, guardErr := s.modelFiles.acquire(ref, false)
		if guardErr != nil {
			return 0, false, guardErr
		}
		defer release()
	}
	var pubFileID uint
	var pubReason string
	write := func(tx *gorm.DB, rec *auditTx) error {
		var storage Storage
		if err := tx.First(&storage, storageID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var model Model
		if w.ExistingModelID != 0 {
			if err := visibleModels(tx).First(&model, w.ExistingModelID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrNotFound
				}
				return err
			}
		} else {
			m := *w.NewModel
			normalizeModelIdentity(&m)
			if err := checkModelSubfolder(&m); err != nil {
				return err
			}
			err := findModelRegistration(tx, &m, &model)
			switch {
			case err == nil:
				if !w.KeepExisting {
					if err := tx.Model(&model).Updates(map[string]any{
						"name": m.Name, "arch": m.Arch, "quant_label": m.QuantLabel,
						"weight_bytes": m.WeightBytes, "dtype": m.Dtype, "meta": m.Meta,
						"image_id": m.ImageID, "readme": m.README, "logo_path": m.LogoPath,
						"origin_created_at": m.OriginCreatedAt, "origin_updated_at": m.OriginUpdatedAt,
						"context_length": m.ContextLength, "precision": m.Precision,
					}).Error; err != nil {
						return err
					}
					if err := tx.First(&model, model.ID).Error; err != nil {
						return err
					}
				}
			case errors.Is(err, gorm.ErrRecordNotFound):
				if err := tx.Create(&m).Error; err != nil {
					return err
				}
				model = m
				created = true
			default:
				return err
			}
		}
		ref := FileRef{ModelID: model.ID, StorageID: storageID, NodeID: 0}
		var existing ModelFile
		err := refQuery(tx, ref).First(&existing).Error
		if err == nil && existing.State == proto.MFPresent && existing.Path != w.RelPath {
			return &StorageImportConflictError{ExistingPath: existing.Path}
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		size := max(w.SizeBytes, 0)
		mf := &ModelFile{
			ModelID: model.ID, StorageID: storageID, NodeID: 0, Path: w.RelPath, State: proto.MFPresent,
			Acquisition: proto.ModelAcquireImported, SizeBytes: size, Downloaded: size, Revision: w.Revision,
		}
		reason := "created"
		var fileID uint
		if err == nil {
			if existing.State == proto.MFDeleting {
				return ErrCacheDeletionPending
			}
			if err := sharedModelPathConflict(tx, ref, mf.Path); err != nil {
				return err
			}
			mf.ID = existing.ID
			res := tx.Model(&existing).Where("state <> ?", proto.MFDeleting).Updates(mf)
			if res.Error != nil {
				return modelFilePathWriteError(tx, ref, mf.Path, res.Error)
			}
			if res.RowsAffected == 0 {
				return ErrCacheDeletionPending
			}
			fileID, reason = existing.ID, "upsert"
		} else {
			if err := sharedModelPathConflict(tx, ref, mf.Path); err != nil {
				return err
			}
			if err := tx.Create(mf).Error; err != nil {
				return modelFilePathWriteError(tx, ref, mf.Path, err)
			}
			fileID = mf.ID
		}
		if model.WeightBytes <= 0 && size > 0 {
			if err := tx.Model(&Model{}).Where("id = ?", model.ID).Update("weight_bytes", size).Error; err != nil {
				return err
			}
		}
		modelID = model.ID
		pubFileID, pubReason = fileID, reason
		if rec != nil {
			fID, rsn := fileID, reason
			rec.afterCommit(func() { s.publishModelFile(fID, rsn) })
			return rec.ok(StorageAuditObject(&storage))
		}
		return nil
	}
	if by != nil {
		err = s.auditedTx(ctx, *by, txOn(s.db), write)
	} else {
		err = s.db.Transaction(func(tx *gorm.DB) error { return write(tx, nil) })
		if err == nil && pubFileID != 0 {
			s.publishModelFile(pubFileID, pubReason)
		}
	}
	if err != nil {
		return 0, false, err
	}
	return modelID, created, nil
}
