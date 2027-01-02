package store

import (
	"errors"
	"path/filepath"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// ReassignRegisteredModelFile corrects the storage of one legacy absolute
// path after the agent has verified it inside the destination. Keep the row
// ID and its metadata: changing ownership must not touch disk or other copies.
func (s *Store) ReassignRegisteredModelFile(dest FileRef, source uint, path string) error {
	release, err := s.reserveModelReassignment(dest, source, path)
	if err != nil {
		return err
	}
	defer release()
	var movedID uint
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		movedID, err = s.reassignRegisteredModelFileTx(tx, dest, source, path)
		return err
	})
	if err == nil {
		s.publishModelFile(movedID, "registered")
	}
	return err
}

// Keep both locations reserved until the transaction has committed or rolled back.
func (s *Store) reserveModelReassignment(dest FileRef, source uint, path string) (func(), error) {
	if source == dest.StorageID || !filepath.IsAbs(path) || dest.NodeID == 0 {
		return nil, ErrStateChanged
	}
	origin := dest
	origin.StorageID = source
	releaseSource, err := s.modelFiles.acquire(origin, false)
	if err != nil {
		return nil, err
	}
	releaseDest, err := s.modelFiles.acquire(dest, false)
	if err != nil {
		releaseSource()
		return nil, err
	}
	return func() {
		releaseDest()
		releaseSource()
	}, nil
}

func (s *Store) reassignRegisteredModelFileTx(tx *gorm.DB, dest FileRef, source uint, path string) (uint, error) {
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
	if err := s.detachLocalRankSource(tx, moved.ID); err != nil {
		return 0, err
	}
	if err := tx.Model(&moved).Update("storage_id", dest.StorageID).Error; err != nil {
		return 0, err
	}
	return moved.ID, nil
}
