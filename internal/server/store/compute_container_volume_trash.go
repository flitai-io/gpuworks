package store

import (
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// The trash of data volumes: which state a volume is in, and what the platform
// does to those that wait for their files to be moved (ccrow.VolumeState has
// the rules).

// UnsettledComputeContainerVolumesAcrossTenants are the volumes whose files a node is
// still to move or erase.
func (s *Store) UnsettledComputeContainerVolumesAcrossTenants() ([]ccrow.Volume, error) {
	db := s.reader()
	var rows []ComputeContainerVolume
	// The first condition is what the partial index holds.
	if err := acrossTenants(db).db.Where("state <> 'active' AND state IN ?",
		[]ccrow.VolumeState{ccrow.VolumeTrashing, ccrow.VolumeRestoring, ccrow.VolumeDeleting}).
		Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return loadVolumes(db, rows)
}

// PurgeDueComputeContainerVolumesAcrossTenants marks the volumes whose time in the
// trash is over as deleting: from then on none can be restored. It takes the
// writer only when there is one.
func (s *Store) PurgeDueComputeContainerVolumesAcrossTenants(now time.Time) error {
	const due = "state <> 'active' AND state IN ? AND purge_at <= ?"
	inTrash := []ccrow.VolumeState{ccrow.VolumeTrashing, ccrow.VolumeTrashed}
	var rows []ComputeContainerVolume
	if err := acrossTenants(s.reader()).db.Select("id", "tenant_id").Where(due, inTrash, now.UTC()).
		Find(&rows).Error; err != nil || len(rows) == 0 {
		return err
	}
	if err := acrossTenants(s.db).db.Model(&ComputeContainerVolume{}).Where(due, inTrash, now.UTC()).
		Updates(map[string]any{"state": ccrow.VolumeDeleting, "purge_at": nil}).Error; err != nil {
		return err
	}
	for _, r := range rows {
		s.publishOwned(r.TenantID, ComputeContainerVolumeTopic, r.ID, ccrow.ChangeUpdated)
	}
	return nil
}

// SettleComputeContainerVolume notes that the files of a volume are where state wants
// them. One in another state by now (deleted again, restored) is left alone:
// its files are to be moved once more.
func (t *TenantStore) SettleComputeContainerVolume(id string, state ccrow.VolumeState) error {
	res := t.computeContainerVolumes(t.db()).Where("id = ? AND state = ?", id, state).Update("state", state.Settled())
	if res.Error == nil && res.RowsAffected > 0 {
		t.s.publishOwned(t.id, ComputeContainerVolumeTopic, id, ccrow.ChangeUpdated)
	}
	return res.Error
}

// trashComputeContainerVolume is the write of the method of that name.
func (t *TenantStore) trashComputeContainerVolume(by *Audit, id string, purgeAt time.Time) error {
	at := purgeAt.UTC()
	return t.moveVolume(by, id, ccrow.VolumeState.CanTrash, func(*gorm.DB, *ComputeContainerVolume) (map[string]any, error) {
		return map[string]any{"state": ccrow.VolumeTrashing, "purge_at": &at}, nil
	})
}

// purgeComputeContainerVolume is the write of the method of that name.
func (t *TenantStore) purgeComputeContainerVolume(by *Audit, id string) error {
	return t.moveVolume(by, id, ccrow.VolumeState.CanPurge, func(*gorm.DB, *ComputeContainerVolume) (map[string]any, error) {
		return map[string]any{"state": ccrow.VolumeDeleting, "purge_at": nil}, nil
	})
}

// restoreComputeContainerVolume is the write of the method of that name.
func (t *TenantStore) restoreComputeContainerVolume(by *Audit, id, name string) error {
	return t.moveVolume(by, id, ccrow.VolumeState.CanRestore, func(tx *gorm.DB, row *ComputeContainerVolume) (map[string]any, error) {
		if name != "" {
			row.Name = name
		}
		if err := t.volumeNameFree(tx, row.UserID, row.Name); err != nil {
			return nil, err
		}
		return map[string]any{"state": ccrow.VolumeRestoring, "purge_at": nil, "name": row.Name}, nil
	})
}

// moveVolume changes volume id, which no compute container mounts, to what change
// says, when its state allows it (ccrow.ErrState), and has its files moved.
func (t *TenantStore) moveVolume(by *Audit, id string, allowed func(ccrow.VolumeState) bool,
	change func(tx *gorm.DB, row *ComputeContainerVolume) (map[string]any, error)) error {
	return t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		row, err := t.volumeRow(t.mark(tx), id)
		if err != nil {
			return err
		}
		mounts, err := volumeMounts(tx, []string{id})
		if err != nil {
			return err
		}
		if mounts[id] != "" {
			return ccrow.ErrVolumeInUse
		}
		if !allowed(row.State) {
			return ccrow.ErrState
		}
		values, err := change(tx, &row)
		if err != nil {
			return err
		}
		if err := t.computeContainerVolumes(t.mark(tx)).Where("id = ?", id).Updates(values).Error; err != nil {
			return computeContainerVolumeWriteError(err)
		}
		t.volumeChanged(w, id, row.Name, ccrow.ChangeUpdated)
		w.then(func() { t.s.publishOwned(t.id, ccrow.TopicVolumeFiles, id, ccrow.ChangeUpdated) })
		return nil
	})
}
