package store

import (
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// RetiredCacheDisposition records an administrator's verification that a
// fenced node's cache is absent. Identifiers are historical snapshots and
// survive deletion of the model, storage, node, file and operator account.
// Ownership: platform.
type RetiredCacheDisposition struct {
	ID               uint
	CreatedAt        time.Time
	ActorID          uint
	Actor            string
	NodeUUID         string
	ModelID          uint
	StorageID        uint
	SharedRemovalID  string `gorm:"index"`
	FileID           uint
	CacheOperationID string
	CacheState       string
	Path             string
	StagedPath       string
	Evidence         string
}

func createRetiredCacheDispositions(db *gorm.DB) error {
	return db.AutoMigrate(&RetiredCacheDisposition{})
}

func (s *Store) RetiredCacheDispositions(sharedRemovalID string) ([]RetiredCacheDisposition, error) {
	var rows []RetiredCacheDisposition
	err := s.reader().Where("shared_removal_id = ?", sharedRemovalID).Order("id").Find(&rows).Error
	return rows, err
}

// RecordRetiredCacheDisposition commits evidence and releases exactly the
// verified registration together while the caller holds the deletion reservation.
func (s *Store) RecordRetiredCacheDisposition(storage *Storage, shared, cache *ModelFile, record RetiredCacheDisposition) error {
	record.ModelID, record.StorageID = cache.ModelID, cache.StorageID
	record.FileID, record.CacheOperationID, record.CacheState = cache.ID, cache.TransferID, cache.State
	if shared != nil {
		record.SharedRemovalID = shared.TransferID
	} else if cache.State != proto.MFDeleting || cache.RemovalNodeID != cache.NodeID ||
		cache.TransferID == "" || cache.RemovalMount == "" {
		return ErrStateChanged
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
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
		return checkedRemovalUpdate(tx.Where("id = ? AND path = ? AND state = ? AND COALESCE(transfer_id, '') = ? AND COALESCE(removal_node_id, 0) = ?", cache.ID, cache.Path, cache.State, cache.TransferID, cache.RemovalNodeID).Delete(&ModelFile{}))
	})
	if err == nil {
		s.publishModelFile(cache.ID, "deleted")
	}
	return err
}
