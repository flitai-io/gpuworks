package store

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// DeleteStorage removes the storage, its registrations and the models selected
// by the caller in one transaction. Physical files are left alone. Omitting
// modelIDs keeps model definitions, as storage deletion previously did.
func (s *Store) DeleteStorage(id uint, modelIDs ...uint) error {
	modelIDs = sortedUnique(modelIDs)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		_, err := s.deleteStorageTx(tx, id, modelIDs)
		return err
	})
	if err != nil {
		return err
	}
	s.publishStorageDeletion(id, modelIDs)
	return nil
}

// DeleteStorageAudited is DeleteStorage recording the audit event in the same
// transaction.
func (s *Store) DeleteStorageAudited(ctx context.Context, by Audit, id uint, modelIDs ...uint) error {
	modelIDs = sortedUnique(modelIDs)
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		row, err := s.deleteStorageTx(tx, id, modelIDs)
		if err != nil {
			return err
		}
		deletedModels := append([]uint(nil), modelIDs...)
		rec.afterCommit(func() { s.publishStorageDeletion(id, deletedModels) })
		return rec.ok(StorageAuditObject(&row))
	})
}

func (s *Store) publishStorageDeletion(id uint, modelIDs []uint) {
	s.publishStorage(id, "deleted")
	for _, modelID := range modelIDs {
		s.Bus.PublishChange("model", uintKey(modelID), "deleted")
	}
}

func (s *Store) deleteStorageTx(tx *gorm.DB, id uint, modelIDs []uint) (Storage, error) {
	var row Storage
	if err := acrossTenants(tx).db.First(&row, id).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return row, ErrNotFound
	} else if err != nil {
		return row, err
	}
	if row.IsDefault {
		return row, ErrStorageIsDefault
	}
	if len(s.modelFiles.deletingModels(id)) > 0 {
		return row, ErrCacheDeletionPending
	}
	if err := checkStorageIdle(tx, id, true); err != nil {
		return row, err
	}
	if len(modelIDs) > 0 {
		deleting := s.modelFiles.deletingModels(0)
		for _, modelID := range modelIDs {
			if deleting[modelID] {
				return row, ErrCacheDeletionPending
			}
		}
		var users []uint
		if err := acrossTenants(tx).db.Model(&Deployment{}).Where("model_id IN ?", modelIDs).Order("id").Pluck("id", &users).Error; err != nil {
			return row, err
		}
		if len(users) > 0 {
			return row, storageInUse(tx, StorageUserIDs{DeploymentIDs: users})
		}
		if err := checkNoCacheDeletion(acrossTenants(tx).db.Where("model_id IN ?", modelIDs)); err != nil {
			return row, err
		}
	}
	if err := s.detachLocalRankSources(tx, tx.Model(&ModelFile{}).Select("id").Where("storage_id = ?", id)); err != nil {
		return row, err
	}
	if err := s.discardLocalRanks(tx, modelIDs); err != nil {
		return row, err
	}
	// A deployment that saved into the storage uses the default order now.
	if err := acrossTenants(tx).db.Model(&Deployment{}).Where("weight_storage_id = ?", id).Update("weight_storage_id", 0).Error; err != nil {
		return row, err
	}
	for _, entity := range []any{&ModelFile{}, &StorageNode{}, &StorageNodeState{}, &StorageCacheOperation{}} {
		if err := acrossTenants(tx).db.Where("storage_id = ?", id).Delete(entity).Error; err != nil {
			return row, err
		}
	}
	if len(modelIDs) > 0 {
		for _, entity := range []any{&ModelFile{}, &Profile{}} {
			if err := acrossTenants(tx).db.Where("model_id IN ?", modelIDs).Delete(entity).Error; err != nil {
				return row, err
			}
		}
		result := acrossTenants(tx).db.Where("id IN ?", modelIDs).Delete(&Model{})
		if result.Error != nil {
			return row, result.Error
		}
		if result.RowsAffected != int64(len(modelIDs)) {
			return row, fmt.Errorf("model cleanup deleted %d rows, expected %d", result.RowsAffected, len(modelIDs))
		}
	}
	return row, acrossTenants(tx).db.Delete(&Storage{}, id).Error
}
