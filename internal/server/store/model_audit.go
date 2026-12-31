package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// RegisterModelAudited creates a new model and records its audit event in the
// same transaction.
func (s *Store) RegisterModelAudited(ctx context.Context, by Audit, m *Model) (*Model, error) {
	normalizeModelIdentity(m)
	if err := checkModelSubfolder(m); err != nil {
		return nil, err
	}
	var out Model
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(m)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			var existing Model
			if err := findModelRegistration(tx, m, &existing); err != nil {
				return err
			}
			return &ModelRegisteredError{Model: &existing}
		}
		out = *m
		return rec.ok(ModelAuditObject(&out))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// FindOrCreateModelAudited registers a model if absent and records its audit
// event in the same transaction; if it already existed, marks unchanged.
func (s *Store) FindOrCreateModelAudited(ctx context.Context, by Audit, m *Model) (*Model, error) {
	if !s.keepsAudit() {
		return s.FindOrCreateModel(m)
	}
	normalizeModelIdentity(m)
	if err := checkModelSubfolder(m); err != nil {
		return nil, err
	}
	var out Model
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(m)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 0 {
			out = *m
			return rec.ok(ModelAuditObject(&out))
		}
		if err := findModelRegistration(tx, m, &out); err != nil {
			return err
		}
		rec.unchanged()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpsertModelAudited creates or updates a model's metadata and records its
// audit event in the same transaction.
func (s *Store) UpsertModelAudited(ctx context.Context, by Audit, m *Model) (*Model, error) {
	normalizeModelIdentity(m)
	if err := checkModelSubfolder(m); err != nil {
		return nil, err
	}
	var out Model
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var existing Model
		err := findModelRegistration(tx, m, &existing)
		if err == nil {
			updates := map[string]any{
				"name": m.Name, "arch": m.Arch, "quant_label": m.QuantLabel,
				"weight_bytes": m.WeightBytes, "dtype": m.Dtype, "meta": m.Meta,
				"image_id": m.ImageID, "readme": m.README, "logo_path": m.LogoPath,
				"origin_created_at": m.OriginCreatedAt, "origin_updated_at": m.OriginUpdatedAt,
				"context_length": m.ContextLength, "precision": m.Precision,
			}
			if err := tx.Model(&existing).Updates(updates).Error; err != nil {
				return err
			}
			if err := tx.First(&out, existing.ID).Error; err != nil {
				return err
			}
			return rec.ok(ModelAuditObject(&out))
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(m)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 0 {
			out = *m
			return rec.ok(ModelAuditObject(&out))
		}
		if err := findModelRegistration(tx, m, &out); err != nil {
			return err
		}
		rec.unchanged()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SetModelSourceURLAudited updates an HTTP directory model's source URL and
// records its audit event in the same transaction.
func (s *Store) SetModelSourceURLAudited(ctx context.Context, by Audit, id uint, sourceURL string) error {
	sourceURL = strings.TrimSpace(sourceURL)
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var current Model
		if err := tx.Where("id = ? AND lower(source) = ?", id, "url").First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if current.SourceURL == sourceURL {
			rec.unchanged()
			return nil
		}
		if err := tx.Model(&Model{}).Where("id = ? AND lower(source) = ?", id, "url").Update("source_url", sourceURL).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.Bus.PublishChange("model", uintKey(id), "source_url") })
		return rec.ok(ModelAuditObject(&current))
	})
}

// SetModelSourceIDAudited renames a local or URL model's source id and records
// its audit event in the same transaction; a no-op marks unchanged.
func (s *Store) SetModelSourceIDAudited(ctx context.Context, by Audit, id uint, sourceID string) (*Model, bool, error) {
	sourceID = strings.Trim(strings.TrimSpace(sourceID), "/")
	var out Model
	var changed bool
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var current Model
		if err := visibleModels(tx).First(&current, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if !ModelSourceIDEditable(&current) {
			return ErrModelSourceIDFixed
		}
		if current.SourceID == sourceID {
			out = current
			rec.unchanged()
			return nil
		}
		var taken Model
		err := modelIdentityQuery(tx, &Model{Source: current.Source, SourceID: sourceID, Revision: current.Revision, ArtifactSubfolder: current.ArtifactSubfolder}).
			Where("id <> ?", id).Select("id").First(&taken).Error
		if err == nil {
			return &ModelSourceIDTakenError{ModelID: taken.ID}
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var active int64
		if err := tx.Model(&ModelFile{}).Where("model_id = ? AND state IN ?", id, modelTransferStates).Count(&active).Error; err != nil {
			return err
		}
		if active > 0 {
			return ErrModelTransferActive
		}
		if err := s.discardLocalRanks(tx, []uint{id}); err != nil {
			return err
		}
		if err := tx.Model(&Model{}).Where("id = ?", id).Update("source_id", sourceID).Error; err != nil {
			return err
		}
		if err := tx.First(&out, id).Error; err != nil {
			return err
		}
		changed = true
		rec.afterCommit(func() { s.Bus.PublishChange("model", uintKey(id), "source_id") })
		return rec.ok(ModelAuditObject(&out))
	})
	if err != nil {
		return nil, false, err
	}
	return &out, changed, nil
}

// SetModelInferenceConfigAudited updates a model's inference contract and
// records its audit event in the same transaction; a no-op marks unchanged.
func (s *Store) SetModelInferenceConfigAudited(ctx context.Context, by Audit, id uint, operations, inputModalities string) (*Model, error) {
	var out Model
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := visibleModels(tx).First(&out, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if out.Operations == operations && out.InputModalities == inputModalities {
			rec.unchanged()
			return nil
		}
		if err := setModelInferenceConfig(tx, id, operations, inputModalities).Error; err != nil {
			return err
		}
		if err := tx.First(&out, id).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.Bus.PublishChange("model", uintKey(id), "inference_config") })
		return rec.ok(ModelAuditObject(&out))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteModelAudited removes one model and records its audit event in the same
// transaction. On refusal it returns the refusal error so the transaction rolls
// back and the audit middleware records the refused outcome.
func (s *Store) DeleteModelAudited(ctx context.Context, by Audit, id uint, withIdleDeployments bool, deleter Deleter) ([]DeploymentReference, error) {
	var deployments []DeploymentReference
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		out, gone, err := s.deleteModelsInTx(tx, []uint{id}, withIdleDeployments, deleter)
		if err != nil {
			return err
		}
		if out[0].Err != nil {
			return out[0].Err
		}
		deployments = out[0].Deployments
		deletedID := out[0].ID
		rec.afterCommit(func() {
			for depID, rows := range gone {
				s.publishDeletedDeployment(depID, rows)
			}
			s.Bus.PublishChange("model", uintKey(deletedID), "deleted")
		})
		return rec.ok(ModelAuditObject(&Model{ID: out[0].ID, Name: out[0].Name}))
	})
	if err != nil {
		return nil, err
	}
	return deployments, nil
}

// DeleteModelsAudited deletes a batch of models in one transaction with
// savepoints, recording one ok event per deleted model and one refused event
// per refused model (skipping not_found, and marking unchanged when 0 events
// are emitted; ADR 0104 decision 3).
func (s *Store) DeleteModelsAudited(ctx context.Context, by Audit, ids []uint, withIdleDeployments bool, deleter Deleter) ([]ModelDeletion, error) {
	ids = sortedUnique(ids)
	var out []ModelDeletion
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var gone map[uint]deletedDeployment
		var err error
		out, gone, err = s.deleteModelsInTx(tx, ids, withIdleDeployments, deleter)
		if err != nil {
			return err
		}
		recorded := 0
		for _, o := range out {
			switch {
			case o.Err == nil:
				if err := rec.ok(ModelAuditObject(&Model{ID: o.ID, Name: o.Name})); err != nil {
					return err
				}
				recorded++
			case errors.Is(o.Err, ErrNotFound):
				// Not found is neither a change nor a refusal (ADR 0104 decision 3).
			default:
				if err := rec.refused(modelDeletionAuditCode(o.Err), ModelAuditObject(&Model{ID: o.ID, Name: o.Name})); err != nil {
					return err
				}
				recorded++
			}
		}
		if recorded == 0 {
			rec.unchanged()
		}
		outcomes := append([]ModelDeletion(nil), out...)
		rec.afterCommit(func() {
			for depID, rows := range gone {
				s.publishDeletedDeployment(depID, rows)
			}
			for _, o := range outcomes {
				if o.Err == nil {
					s.Bus.PublishChange("model", uintKey(o.ID), "deleted")
				}
			}
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) deleteModelsInTx(tx *gorm.DB, ids []uint, withIdleDeployments bool, by Deleter) ([]ModelDeletion, map[uint]deletedDeployment, error) {
	out, gone := make([]ModelDeletion, len(ids)), map[uint]deletedDeployment{}
	if len(ids) == 0 {
		return out, gone, nil
	}
	// Read ownership with the public names. An ordinary batch needs no
	// additional statements, regardless of the number of models.
	var models []struct {
		ID             uint
		Name, SourceID string
		RankModelID    uint
	}
	if err := visibleModels(tx).Model(&Model{}).
		Select("DISTINCT models.id, models.name, models.source_id, local_rank_links.rank_model_id").
		Joins("LEFT JOIN local_rank_links ON local_rank_links.root_model_id = models.id").
		Where("models.id IN ?", ids).Scan(&models).Error; err != nil {
		return nil, nil, err
	}
	names := make(map[uint]string, len(models))
	owners := make(map[uint]uint)
	for _, m := range models {
		names[m.ID] = cmp.Or(m.Name, m.SourceID, fmt.Sprintf("#%d", m.ID))
		if m.RankModelID != 0 {
			owners[m.RankModelID] = m.ID
		}
	}
	refs, err := modelReferences(tx, ids, owners)
	if err != nil {
		return nil, nil, err
	}
	var pendingIDs []uint
	if err := tx.Model(&ModelFile{}).Distinct("model_id").Where("model_id IN ? AND state = ?", ids, proto.MFDeleting).Pluck("model_id", &pendingIDs).Error; err != nil {
		return nil, nil, err
	}
	pending := s.modelFiles.deletingModels(0)
	for _, id := range pendingIDs {
		pending[id] = true
	}
	// Resolve busy ranks in one query. A single transfer must not force a
	// failed savepoint and a retry for every unrelated model in the batch.
	busy, err := s.rankRemovalRefusals(tx, slices.Collect(maps.Keys(owners)))
	if err != nil {
		return nil, nil, err
	}
	transferring := map[uint]bool{}
	for rank, reason := range busy {
		if reason == ErrCacheDeletionPending {
			pending[owners[rank]] = true
		} else {
			transferring[owners[rank]] = true
		}
	}
	var eligible []int
	for i, id := range ids {
		out[i] = ModelDeletion{ID: id, Name: names[id]}
		switch {
		case out[i].Name == "":
			out[i].Err = ErrNotFound
		case len(refs[id]) > 0 && (!withIdleDeployments || !by.MayDeleteWith(refs[id])):
			out[i].Err = modelInUse(refs[id], by)
		case pending[id]:
			out[i].Err = ErrCacheDeletionPending
		case transferring[id]:
			out[i].Err = errLocalRankTransferActive
		default:
			eligible = append(eligible, i)
		}
	}
	together := make([]uint, len(eligible))
	for n, i := range eligible {
		together[n] = ids[i]
	}
	rows, err := s.deleteModelsSavepoint(tx, together, refs, len(owners) > 0)
	if err == nil {
		for _, i := range eligible {
			out[i].Deployments = refs[ids[i]]
		}
		return out, rows, nil
	}
	if !itemRefusal(err) {
		return nil, nil, err
	}
	for _, i := range eligible {
		id := ids[i]
		rows, err := s.deleteModelsSavepoint(tx, []uint{id}, refs, len(owners) > 0)
		switch {
		case err == nil:
			out[i].Deployments = refs[id]
			maps.Copy(gone, rows)
		case itemRefusal(err):
			out[i].Err = err
		default:
			return nil, nil, err
		}
	}
	return out, gone, nil
}

func modelDeletionAuditCode(err error) string {
	var inUse *InUseError
	if errors.As(err, &inUse) && inUse.Code != "" {
		return inUse.Code
	}
	status := http.StatusInternalServerError
	if errors.Is(err, ErrCacheDeletionPending) || errors.Is(err, ErrStateChanged) {
		status = http.StatusConflict
	}
	code, _ := messages.HTTPErrorCode(status, err)
	return code
}

// RegisterLocalModelAudited creates or updates a local model and its
// registered file and records its audit event in the same transaction.
func (s *Store) RegisterLocalModelAudited(ctx context.Context, by Audit, m *Model, ref FileRef, path string, sizeBytes int64, updateMetadata, createOnly bool) (*Model, *ModelFile, error) {
	normalizeModelIdentity(m)
	ref = s.resolveRef(ref)
	storageID, nodeID := ref.StorageID, ref.NodeID
	var out Model
	var mf ModelFile
	var release func()
	defer func() {
		if release != nil {
			release()
		}
	}()
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if createOnly {
			if err := checkUnregisteredModelDirectory(tx, ref, path); err != nil {
				return err
			}
		}
		var existing Model
		err := findModelRegistration(tx, m, &existing)
		found := err == nil
		switch {
		case found:
			out = existing
		case errors.Is(err, gorm.ErrRecordNotFound):
			if err := tx.Create(m).Error; err != nil {
				return err
			}
			out = *m
		default:
			return err
		}
		ref.ModelID = out.ID
		release, err = s.modelFiles.acquire(ref, false)
		if err != nil {
			return err
		}
		fileErr := refQuery(tx, ref).First(&mf).Error
		if fileErr != nil && !errors.Is(fileErr, gorm.ErrRecordNotFound) {
			return fileErr
		}
		if mf.State == proto.MFDeleting {
			return ErrCacheDeletionPending
		}
		if createOnly && found && existing.Arch != "" && m.Arch != "" && existing.Arch != m.Arch {
			return &ModelSourceIDTakenError{ModelID: existing.ID}
		}
		if found && !createOnly && updateMetadata {
			m.ID = existing.ID
			if err := tx.Model(&existing).Updates(map[string]any{
				"name": m.Name, "arch": m.Arch, "quant_label": m.QuantLabel,
				"weight_bytes": m.WeightBytes, "dtype": m.Dtype, "meta": m.Meta, "image_id": m.ImageID,
				"readme": m.README, "logo_path": m.LogoPath, "origin_created_at": m.OriginCreatedAt,
				"origin_updated_at": m.OriginUpdatedAt, "context_length": m.ContextLength, "precision": m.Precision,
			}).Error; err != nil {
				return err
			}
			if err := tx.First(&out, out.ID).Error; err != nil {
				return err
			}
		}
		if errors.Is(fileErr, gorm.ErrRecordNotFound) {
			mf = ModelFile{ModelID: out.ID, StorageID: storageID, NodeID: nodeID, Path: path, State: proto.MFRegistered, Acquisition: proto.ModelAcquireRegistered, SizeBytes: sizeBytes, Downloaded: sizeBytes}
			if err := tx.Create(&mf).Error; err != nil {
				return err
			}
		} else {
			if createOnly {
				return &ModelRegisteredError{Model: &out}
			}
			if err := s.replaceLocalRankSource(tx, &mf, path, sizeBytes); err != nil {
				return err
			}
			res := tx.Model(&mf).Where("state <> ?", proto.MFDeleting).Updates(map[string]any{"path": path, "state": proto.MFRegistered, "acquisition": proto.ModelAcquireRegistered, "size_bytes": sizeBytes, "downloaded": sizeBytes, "message": ""})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrCacheDeletionPending
			}
		}
		if err := checkNodeDirectoryOverlap(tx, ref, path, mf.ID); err != nil {
			return err
		}
		mid, mfID := out.ID, mf.ID
		rec.afterCommit(func() {
			s.Bus.PublishChange("model", uintKey(mid), "local_registered")
			s.publishModelFile(mfID, proto.MFRegistered)
		})
		return rec.ok(ModelAuditObject(&out))
	})
	if err != nil {
		return nil, nil, err
	}
	return &out, &mf, nil
}
