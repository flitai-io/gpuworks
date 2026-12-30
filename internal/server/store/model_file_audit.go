package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// LocalDownloadItem describes one node-local model download preparation or
// owner update executed together in StartLocalModelDownloadsAudited.
type LocalDownloadItem struct {
	Ref              FileRef
	Path             string
	ExistingID       uint
	ExistingTransfer string
	ClearOwnerOnly   bool
}

// StartLocalModelDownloadsAudited prepares one or more local node downloads
// for model m and records one audit event for m in the same transaction.
func (s *Store) StartLocalModelDownloadsAudited(ctx context.Context, by Audit, m *Model, items []LocalDownloadItem) error {
	if len(items) == 0 {
		return nil
	}
	releases := make([]func(), 0, len(items))
	defer func() {
		for _, r := range releases {
			r()
		}
	}()
	for i := range items {
		items[i].Ref = s.resolveRef(items[i].Ref)
		if !items[i].ClearOwnerOnly {
			release, err := s.modelFiles.acquire(items[i].Ref, false)
			if err != nil {
				return err
			}
			releases = append(releases, release)
		}
	}
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var published []struct {
			id    uint
			state string
		}
		for _, item := range items {
			if item.ClearOwnerOnly {
				if err := tx.Model(&ModelFile{}).
					Where("id = ? AND transfer_id = ? AND acquisition IN ?", item.ExistingID, item.ExistingTransfer, []string{proto.ModelAcquireDownload, proto.ModelAcquireAuto}).
					Update("download_deployment_id", 0).Error; err != nil {
					return err
				}
				continue
			}
			updates := transferReset(item.Path, proto.MFPending, proto.ModelAcquireDownload, map[string]any{
				"revision": "", "transfer_id": auth.NewUUID(), "download_deployment_id": 0,
			})
			mf, err := prepareModelFileTx(tx, item.Ref, item.Path, updates)
			if err != nil {
				return err
			}
			published = append(published, struct {
				id    uint
				state string
			}{mf.ID, mf.State})
		}
		rec.afterCommit(func() {
			for _, p := range published {
				s.publishModelFile(p.id, p.state)
			}
		})
		return rec.ok(ModelAuditObject(m))
	})
}

// PrepareSharedModelDownloadAudited claims the observed shared location and
// records the model's audit event in the same transaction.
func (s *Store) PrepareSharedModelDownloadAudited(ctx context.Context, by Audit, m *Model, ref FileRef, path string, writerID, deploymentID uint, observed *ModelFile) (*ModelFile, error) {
	ref = s.resolveRef(ref)
	release, err := s.modelFiles.acquire(ref, false)
	if err != nil {
		return nil, err
	}
	defer release()
	var row ModelFile
	err = s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		err := refQuery(tx, ref).First(&row).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			if observed != nil {
				return ErrModelDownloadInactive
			}
		case err != nil:
			return err
		default:
			if row.State == proto.MFDeleting {
				return ErrCacheDeletionPending
			}
			if observed == nil || row.ID != observed.ID || row.State != observed.State || row.TransferID != observed.TransferID || row.WriterNodeID != observed.WriterNodeID || row.DownloadDeploymentID != observed.DownloadDeploymentID {
				return ErrModelDownloadInactive
			}
			if row.Ready() || TransferUnderWay(&row) {
				return ErrModelDownloadInactive
			}
		}
		if err := sharedModelPathConflict(tx, ref, path); err != nil {
			return err
		}
		if row.ID == 0 {
			row = ModelFile{ModelID: ref.ModelID, StorageID: ref.StorageID, NodeID: ref.NodeID, Path: path}
			if err := tx.Create(&row).Error; err != nil {
				return modelFilePathWriteError(tx, ref, path, err)
			}
		}
		updates := transferReset(path, proto.MFPending, proto.ModelAcquireDownload, map[string]any{
			"revision": "", "transfer_id": auth.NewUUID(), "writer_node_id": writerID, "download_deployment_id": deploymentID,
		})
		if err := tx.Model(&ModelFile{}).Where("id = ?", row.ID).Updates(updates).Error; err != nil {
			return modelFilePathWriteError(tx, ref, path, err)
		}
		if err := tx.First(&row, row.ID).Error; err != nil {
			return err
		}
		id, state := row.ID, row.State
		rec.afterCommit(func() { s.publishModelFile(id, state) })
		return rec.ok(ModelAuditObject(m))
	})
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ClearDownloadDeploymentAudited detaches a running transfer from its owning
// deployment and records an audit event; if already detached, marks unchanged.
func (s *Store) ClearDownloadDeploymentAudited(ctx context.Context, by Audit, m *Model, id uint, transferID string) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var row ModelFile
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				rec.unchanged()
				return nil
			}
			return err
		}
		if row.TransferID != transferID || (row.Acquisition != proto.ModelAcquireDownload && row.Acquisition != proto.ModelAcquireAuto) || row.DownloadDeploymentID == 0 {
			rec.unchanged()
			return nil
		}
		if err := tx.Model(&ModelFile{}).
			Where("id = ? AND transfer_id = ? AND acquisition IN ?", id, transferID, []string{proto.ModelAcquireDownload, proto.ModelAcquireAuto}).
			Update("download_deployment_id", 0).Error; err != nil {
			return err
		}
		return rec.ok(ModelAuditObject(m))
	})
}

// CancelModelDownloadAudited cancels an active model download and records the
// audit event in the same transaction; an already-canceled row marks unchanged.
func (s *Store) CancelModelDownloadAudited(ctx context.Context, by Audit, m *Model, id uint, transferID, message string) (*ModelFile, error) {
	var out ModelFile
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var row ModelFile
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if row.State == proto.MFCanceled {
			out = row
			rec.unchanged()
			return nil
		}
		if row.Acquisition != proto.ModelAcquireDownload || row.Ready() || row.State == proto.MFDeleting {
			return ErrModelDownloadInactive
		}
		result := tx.Model(&ModelFile{}).
			Where("id = ? AND transfer_id = ? AND acquisition = ? AND state NOT IN ?", id, transferID, proto.ModelAcquireDownload, []string{proto.MFPresent, proto.MFRegistered, proto.MFDeleting, proto.MFCanceled}).
			Updates(map[string]any{"state": proto.MFCanceled, "rate_bps": 0, "message": message, "transfer_error_code": "", "download_deployment_id": 0})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrModelDownloadInactive
		}
		if err := tx.First(&out, id).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.publishModelFile(id, proto.MFCanceled) })
		return rec.ok(ModelAuditObject(m))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ModelPathCompletion supplies optional revision pinning and missing metadata
// filled atomically alongside RegisterModelPathAudited.
type ModelPathCompletion struct {
	PinRevision string
	FillFrom    *Model
}

// RegisterModelPathAudited registers (or reassigns from reassignFrom) a
// node-local model directory, optionally pins/completes missing model metadata,
// and records the audit event in one atomic transaction.
func (s *Store) RegisterModelPathAudited(ctx context.Context, by Audit, m *Model, ref FileRef, reassignFrom uint, path string, sizeBytes int64, complete ModelPathCompletion) error {
	ref = s.resolveRef(ref)
	if reassignFrom != 0 {
		if reassignFrom == ref.StorageID || !filepath.IsAbs(path) || ref.NodeID == 0 {
			return ErrStateChanged
		}
		for _, sid := range []uint{reassignFrom, ref.StorageID} {
			release, err := s.modelFiles.acquire(FileRef{ModelID: ref.ModelID, StorageID: sid, NodeID: ref.NodeID}, false)
			if err != nil {
				return err
			}
			defer release()
		}
	} else {
		release, err := s.modelFiles.acquire(ref, false)
		if err != nil {
			return err
		}
		defer release()
	}
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var mfID uint
		var mfState string
		if reassignFrom != 0 {
			id, err := reassignRegisteredModelFileTx(tx, ref, reassignFrom, path)
			if err != nil {
				return err
			}
			mfID, mfState = id, "registered"
		} else {
			updates := transferReset(path, proto.MFRegistered, proto.ModelAcquireRegistered, map[string]any{
				"size_bytes": sizeBytes, "downloaded": sizeBytes,
			})
			mf, err := prepareModelFileTx(tx, ref, path, updates)
			if err != nil {
				return err
			}
			mfID, mfState = mf.ID, mf.State
		}
		if err := completeModelFromLocalCopyTx(tx, m.ID, complete); err != nil {
			return err
		}
		rec.afterCommit(func() { s.publishModelFile(mfID, mfState) })
		return rec.ok(ModelAuditObject(m))
	})
}

func prepareModelFileTx(tx *gorm.DB, ref FileRef, path string, updates map[string]any) (*ModelFile, error) {
	if updates["acquisition"] != proto.ModelAcquireRegistered {
		var err error
		path, err = localModelTransferPath(tx, ref, path)
		if err != nil {
			return nil, err
		}
		updates["path"] = path
	}
	if err := sharedModelPathConflict(tx, ref, path); err != nil {
		return nil, err
	}
	if err := checkNodeRowAllowed(tx, ref); err != nil {
		return nil, err
	}
	mf, err := ensureModelFile(tx, ref, path)
	if err != nil {
		return nil, modelFilePathWriteError(tx, ref, path, err)
	}
	if ref.NodeID != 0 && path != "" {
		if size, ok := updates["size_bytes"].(int64); ok && updates["acquisition"] == proto.ModelAcquireRegistered {
			err = replaceLocalRankSource(tx, mf, path, size)
		} else if mf.Ready() || mf.Acquisition == proto.ModelAcquireRegistered {
			err = detachLocalRankSource(tx, mf.ID)
		}
		if err != nil {
			return nil, err
		}
		if err := checkNodeDirectoryOverlap(tx, ref, path, mf.ID); err != nil {
			return nil, err
		}
	}
	res := tx.Model(&ModelFile{}).Where("id = ? AND state <> ?", mf.ID, proto.MFDeleting).Updates(updates)
	if res.Error != nil {
		return nil, modelFilePathWriteError(tx, ref, path, res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, ErrCacheDeletionPending
	}
	if err := tx.First(mf, mf.ID).Error; err != nil {
		return nil, err
	}
	return mf, nil
}

func reassignRegisteredModelFileTx(tx *gorm.DB, dest FileRef, source uint, path string) (uint, error) {
	if err := checkUnregisteredModelDirectory(tx, dest, path); err != nil {
		return 0, err
	}
	origin := FileRef{ModelID: dest.ModelID, NodeID: dest.NodeID, StorageID: source}
	var moved ModelFile
	if err := refQuery(tx, origin).First(&moved).Error; err != nil {
		return 0, err
	}
	if moved.Path != path || !proto.ModelFileStateReady(moved.State) || moved.Acquisition != proto.ModelAcquireRegistered {
		return 0, ErrStateChanged
	}
	var state StorageNodeState
	if err := tx.Where("storage_id = ? AND node_id = ?", source, dest.NodeID).First(&state).Error; err != nil {
		return 0, err
	}
	if !filepath.IsAbs(state.Path) || StoragePathWithin(state.Path, path) {
		return 0, ErrStateChanged
	}
	var count int64
	if err := tx.Model(&Storage{}).Where("id IN ? AND type = ?", []uint{source, dest.StorageID}, proto.StorageLocal).Count(&count).Error; err != nil {
		return 0, err
	}
	if count != 2 {
		return 0, ErrStateChanged
	}
	if err := refQuery(tx, dest).First(&ModelFile{}).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		if err != nil {
			return 0, err
		}
		return 0, ErrStateChanged
	}
	if err := checkEvictionRows(tx, []ModelFile{moved}); err != nil {
		return 0, err
	}
	if err := detachLocalRankSource(tx, moved.ID); err != nil {
		return 0, err
	}
	if err := tx.Model(&moved).Update("storage_id", dest.StorageID).Error; err != nil {
		return 0, err
	}
	return moved.ID, nil
}

func completeModelFromLocalCopyTx(tx *gorm.DB, modelID uint, complete ModelPathCompletion) error {
	if commit := strings.TrimSpace(complete.PinRevision); commit != "" {
		var model Model
		if err := tx.First(&model, modelID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if !isCommitRevision(model.Revision) {
			var copies int64
			if err := tx.Model(&ModelFile{}).Where("model_id = ?", modelID).Count(&copies).Error; err != nil {
				return err
			}
			if copies <= 1 {
				candidate := model
				candidate.Revision = commit
				var clash int64
				if err := modelIdentityQuery(tx.Model(&Model{}), &candidate).Where("id <> ?", modelID).Count(&clash).Error; err != nil {
					return err
				}
				if clash == 0 {
					if err := tx.Model(&Model{}).Where("id = ?", modelID).Update("revision", commit).Error; err != nil {
						return err
					}
				}
			}
		}
	}
	if complete.FillFrom == nil {
		return nil
	}
	var current Model
	if err := tx.First(&current, modelID).Error; err != nil {
		return err
	}
	changed := false
	fill := func(have *string, want string) {
		if *have == "" && want != "" {
			*have, changed = want, true
		}
	}
	local := complete.FillFrom
	fill(&current.Meta, local.Meta)
	fill(&current.Arch, local.Arch)
	fill(&current.Dtype, local.Dtype)
	fill(&current.Precision, local.Precision)
	fill(&current.README, local.README)
	if current.ContextLength == 0 && local.ContextLength > 0 {
		current.ContextLength, changed = local.ContextLength, true
	}
	if current.WeightBytes == 0 && local.WeightBytes > 0 {
		current.WeightBytes, changed = local.WeightBytes, true
	}
	if !changed {
		return nil
	}
	return tx.Model(&current).Updates(map[string]any{
		"meta": current.Meta, "arch": current.Arch, "dtype": current.Dtype,
		"precision": current.Precision, "readme": current.README,
		"context_length": current.ContextLength, "weight_bytes": current.WeightBytes,
	}).Error
}

// EvictConfirmedModelFileAudited removes a confirmed node-local model file row
// and records its audit event in the same transaction.
func (s *Store) EvictConfirmedModelFileAudited(ctx context.Context, by Audit, m *Model, ref FileRef, removed *ModelFile) (ModelFileEviction, error) {
	ref = s.resolveRef(ref)
	var out ModelFileEviction
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := checkModelFileEviction(tx, ref); err != nil {
			return err
		}
		var mf ModelFile
		err := refQuery(tx, ref).First(&mf).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			rec.unchanged()
			return nil
		}
		if err != nil {
			return err
		}
		if removed != nil && (mf.ID != removed.ID || mf.Path != removed.Path) {
			return ErrStateChanged
		}
		out.LogicalBytes = mf.SizeBytes
		out.PhysicalBytes = mf.Downloaded
		if err := detachLocalRankSource(tx, mf.ID); err != nil {
			return err
		}
		if err := tx.Delete(&mf).Error; err != nil {
			return err
		}
		deletedID := mf.ID
		rec.afterCommit(func() { s.publishModelFile(deletedID, "deleted") })
		return rec.ok(ModelAuditObject(m))
	})
	return out, err
}

// DeleteModelFileRowAudited deletes one non-deleting model file row and records
// its audit event in the same transaction.
func (s *Store) DeleteModelFileRowAudited(ctx context.Context, by Audit, m *Model, id uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := detachLocalRankSource(tx, id); err != nil {
			return err
		}
		res := tx.Where("state <> ?", proto.MFDeleting).Delete(&ModelFile{}, id)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			rec.unchanged()
			return nil
		}
		rec.afterCommit(func() { s.publishModelFile(id, "deleted") })
		return rec.ok(ModelAuditObject(m))
	})
}

// CompleteCacheDeletionAudited finalizes a pending deletion row and records
// its audit event in the same transaction.
func (s *Store) CompleteCacheDeletionAudited(ctx context.Context, by Audit, m *Model, row *ModelFile) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		res := tx.Where("id = ? AND state = ? AND transfer_id = ? AND path = ?", row.ID, proto.MFDeleting, row.TransferID, row.Path).Delete(&ModelFile{})
		if res.Error != nil {
			return res.Error
		}
		if row.RemovalNodeID != 0 && res.RowsAffected != 1 {
			return ErrStateChanged
		}
		if res.RowsAffected == 0 {
			rec.unchanged()
			return nil
		}
		id := row.ID
		rec.afterCommit(func() { s.publishModelFile(id, "deleted") })
		return rec.ok(ModelAuditObject(m))
	})
}

// RecordRetiredCacheDispositionAudited records an administrator's retired
// cache attestation and its audit event in the same transaction.
func (s *Store) RecordRetiredCacheDispositionAudited(ctx context.Context, by Audit, m *Model, storage *Storage, shared, cache *ModelFile, record RetiredCacheDisposition) error {
	record.ModelID, record.StorageID = cache.ModelID, cache.StorageID
	record.FileID, record.CacheOperationID, record.CacheState = cache.ID, cache.TransferID, cache.State
	if shared != nil {
		record.SharedRemovalID = shared.TransferID
	} else if cache.State != proto.MFDeleting || cache.RemovalNodeID != cache.NodeID ||
		cache.TransferID == "" || cache.RemovalMount == "" {
		return ErrStateChanged
	}
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := checkEvictionStorageRevision(tx, storage); err != nil {
			return err
		}
		if shared != nil {
			result := tx.Where("id = ? AND state = ? AND transfer_id = ? AND removal_node_id = ?", shared.ID, proto.MFDeleting, shared.TransferID, cache.NodeID).Take(&ModelFile{})
			if result.Error == gorm.ErrRecordNotFound {
				return ErrStateChanged
			}
			if result.Error != nil {
				return result.Error
			}
		}
		if err := tx.Create(&record).Error; err != nil {
			return err
		}
		if err := checkedRemovalUpdate(tx.Where("id = ? AND path = ? AND state = ? AND COALESCE(transfer_id, '') = ? AND COALESCE(removal_node_id, 0) = ?", cache.ID, cache.Path, cache.State, cache.TransferID, cache.RemovalNodeID).Delete(&ModelFile{})); err != nil {
			return err
		}
		cacheID := cache.ID
		rec.afterCommit(func() { s.publishModelFile(cacheID, "deleted") })
		return rec.ok(ModelAuditObject(m))
	})
}
