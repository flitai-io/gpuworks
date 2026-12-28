package store

import (
	"errors"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// ComputeContainerSharedDirTopic is the bus topic of shared directory changes; the
// key is the directory's ID.
const ComputeContainerSharedDirTopic = "compute_container_shared_dir"

func (r ComputeContainerSharedDir) ccrow() ccrow.SharedDir {
	return ccrow.SharedDir{ID: r.ID, Name: r.Name, StorageID: r.StorageID, Rel: r.Rel, ReadOnly: r.ReadOnly}
}

// ComputeContainerSharedDirs lists the shared directories by name.
func (s *Store) ComputeContainerSharedDirs() ([]ccrow.SharedDir, error) {
	var rows []ComputeContainerSharedDir
	if err := s.reader().Order("name").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]ccrow.SharedDir, len(rows))
	for i, r := range rows {
		out[i] = r.ccrow()
	}
	return out, nil
}

// saveComputeContainerSharedDir is the write of the method of that name.
func (s *Store) saveComputeContainerSharedDir(by *Audit, dir ccrow.SharedDir) (ccrow.SharedDir, error) {
	row := ComputeContainerSharedDir{ID: dir.ID, Name: dir.Name, StorageID: dir.StorageID, Rel: dir.Rel, ReadOnly: dir.ReadOnly}
	err := s.computeContainerWrite(by, s.db, func(tx *gorm.DB, w *written) error {
		if row.ID != 0 {
			if err := requireSharedDir(tx, row.ID); err != nil {
				return err
			}
		}
		var storages, taken int64
		if err := tx.Model(&Storage{}).Where("id = ?", row.StorageID).Count(&storages).Error; err != nil {
			return err
		}
		if storages == 0 {
			return ccrow.ErrNotFound
		}
		if err := tx.Model(&ComputeContainerSharedDir{}).Where("name = ? AND id <> ?", row.Name, row.ID).Count(&taken).Error; err != nil {
			return err
		}
		if taken > 0 {
			return ccrow.ErrNameTaken
		}
		var err error
		if row.ID == 0 {
			err = tx.Create(&row).Error
		} else {
			err = tx.Model(&ComputeContainerSharedDir{}).Where("id = ?", row.ID).Select("*").Omit("id").Updates(&row).Error
		}
		if err != nil {
			return sharedDirWriteError(err)
		}
		w.changed(ComputeContainerSharedDirAuditObject(row.ID, row.Name))
		w.then(func() { s.Bus.PublishChange(ComputeContainerSharedDirTopic, uintKey(row.ID), ccrow.ChangeUpdated) })
		return nil
	})
	if err != nil {
		return ccrow.SharedDir{}, err
	}
	return row.ccrow(), nil
}

func sharedDirWriteError(err error) error {
	if isUniqueConstraint(err) {
		return ccrow.ErrNameTaken
	}
	return err
}

func requireSharedDir(tx *gorm.DB, id uint) error {
	_, err := sharedDir(tx, id)
	return err
}

func sharedDir(tx *gorm.DB, id uint) (ComputeContainerSharedDir, error) {
	var row ComputeContainerSharedDir
	err := tx.Select("id", "name").Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, ccrow.ErrNotFound
	}
	return row, err
}

// deleteComputeContainerSharedDir is the write of the method of that name.
func (s *Store) deleteComputeContainerSharedDir(by *Audit, id uint) error {
	return s.computeContainerWrite(by, s.db, func(tx *gorm.DB, w *written) error {
		row, err := sharedDir(tx, id)
		if err != nil {
			return err
		}
		refused, err := deleteComputeContainerSharedDirsTx(tx, []uint{id})
		if err != nil {
			return err
		}
		w.changed(ComputeContainerSharedDirAuditObject(id, row.Name))
		w.then(func() { s.Bus.PublishChange(ComputeContainerSharedDirTopic, uintKey(id), ccrow.ChangeDeleted) })
		return refused[id]
	})
}

// deleteComputeContainerSharedDirsTx removes the directories ids that no
// compute container mounts and answers the refusal of each one kept.
func deleteComputeContainerSharedDirsTx(tx *gorm.DB, ids []uint) (map[uint]error, error) {
	var mounted []uint
	if err := acrossTenants(tx).db.Model(&ComputeContainerMount{}).Where("kind = ? AND ref_id IN ?", ccrow.MountShared, ids).
		Distinct().Pluck("ref_id", &mounted).Error; err != nil {
		return nil, err
	}
	refused := map[uint]error{}
	for _, id := range mounted {
		refused[id] = &InUseError{Code: messages.ErrorComputeContainerSharedDirInUse,
			Fallback: "compute containers mount the shared directory", Err: ccrow.ErrState}
	}
	var gone []uint
	for _, id := range ids {
		if refused[id] == nil {
			gone = append(gone, id)
		}
	}
	return refused, inChunks(gone, func(chunk []uint) error {
		return tx.Where("id IN ?", chunk).Delete(&ComputeContainerSharedDir{}).Error
	})
}
