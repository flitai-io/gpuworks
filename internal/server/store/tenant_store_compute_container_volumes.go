package store

import (
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Data volumes of the tenant (ADR 0173): they outlive the compute containers that
// mount them.

func (t *TenantStore) volumeRow(db *gorm.DB, id string) (ComputeContainerVolume, error) {
	var row ComputeContainerVolume
	err := t.computeContainerVolumes(db).Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, ccrow.ErrVolumeMissing
	}
	return row, err
}

// createComputeContainerVolume is the write of the method of that name.
func (t *TenantStore) createComputeContainerVolume(by *Audit, v ccrow.Volume, most int) (ccrow.Volume, error) {
	var id string
	err := t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		var err error
		if id, err = t.createVolume(tx, v, most); err != nil {
			return err
		}
		t.volumeChanged(w, id, v.Name, ccrow.ChangeUpdated)
		return nil
	})
	if err != nil {
		return ccrow.Volume{}, err
	}
	return t.ComputeContainerVolume(id)
}

// volumeChanged records on w a change of volume id and announces it.
func (t *TenantStore) volumeChanged(w *written, id, name, reason string) {
	w.changed(ComputeContainerVolumeAuditObject(ccrow.Volume{ID: id, Name: name, TenantID: uint(t.id)}))
	w.then(func() { t.s.publishOwned(t.id, ComputeContainerVolumeTopic, id, reason) })
}

// volumesLeft refuses account userID one more volume when it keeps most (0: no
// limit). Those in the trash count: they take up space as the others do.
func (t *TenantStore) volumesLeft(tx *gorm.DB, userID uint, most int) error {
	var kept int64
	if err := t.computeContainerVolumes(t.mark(tx)).Where("user_id = ? AND state <> ?", userID, ccrow.VolumeDeleting).Count(&kept).Error; err != nil {
		return err
	}
	return oneMore(ccrow.QuotaVolumes, int(kept), most)
}

func (t *TenantStore) createVolume(tx *gorm.DB, v ccrow.Volume, most int) (string, error) {
	if err := t.requireAccount(tx, v.UserID); err != nil {
		return "", err
	}
	var storages int64
	if err := tx.Model(&Storage{}).Where("id = ?", v.StorageID).Count(&storages).Error; err != nil {
		return "", err
	}
	if storages == 0 {
		return "", ccrow.ErrNotFound
	}
	if err := t.volumeNameFree(tx, v.UserID, v.Name); err != nil {
		return "", err
	}
	if err := t.volumesLeft(tx, v.UserID, most); err != nil {
		return "", err
	}
	id, err := newRandomID("vol-")
	if err != nil {
		return "", err
	}
	return id, computeContainerVolumeWriteError(t.mark(tx).Create(&ComputeContainerVolume{ID: id, TenantID: t.id, UserID: v.UserID, Name: v.Name,
		StorageID: v.StorageID, Format: v.Format, LimitBytes: v.LimitBytes, State: ccrow.VolumeActive, CreatedAt: time.Now().UTC()}).Error)
}

func computeContainerVolumeWriteError(err error) error {
	if isUniqueConstraint(err) {
		return ccrow.ErrNameTaken
	}
	return err
}

// volumeNameFree refuses a name another volume of userID holds
// (ccrow.ErrNameTaken).
func (t *TenantStore) volumeNameFree(tx *gorm.DB, userID uint, name string) error {
	var states []ccrow.VolumeState
	if err := t.computeContainerVolumes(t.mark(tx)).Where("user_id = ? AND name = ?", userID, name).Pluck("state", &states).Error; err != nil {
		return err
	}
	if slices.ContainsFunc(states, ccrow.VolumeState.HoldsName) {
		return ccrow.ErrNameTaken
	}
	return nil
}

// attachVolume is the volume a new compute container w mounts: a new one, or the
// owner's w.VolumeID that no compute container mounts, or none.
func (t *TenantStore) attachVolume(tx *gorm.DB, w ccrow.ComputeContainer, newVolume *ccrow.Volume, most int) (string, error) {
	if newVolume != nil {
		v := *newVolume
		v.UserID = w.UserID
		return t.createVolume(tx, v, most)
	}
	if w.VolumeID == "" {
		return "", nil
	}
	row, err := t.volumeRow(t.mark(tx), w.VolumeID)
	if err != nil {
		return "", err
	}
	if row.UserID != w.UserID || !row.State.CanMount() {
		return "", ccrow.ErrVolumeMissing
	}
	mounts, err := volumeMounts(tx, []string{row.ID})
	if err != nil {
		return "", err
	}
	if mounts[row.ID] != "" {
		return "", ccrow.ErrVolumeInUse
	}
	return row.ID, nil
}

// ComputeContainerVolume is volume id of the tenant.
func (t *TenantStore) ComputeContainerVolume(id string) (ccrow.Volume, error) {
	db := t.reader()
	row, err := t.volumeRow(db, id)
	if err != nil {
		return ccrow.Volume{}, err
	}
	out, err := loadVolumes(db, []ComputeContainerVolume{row})
	if err != nil {
		return ccrow.Volume{}, err
	}
	return out[0], nil
}

// ComputeContainerVolumesByID are the tenant's volumes among ids.
func (t *TenantStore) ComputeContainerVolumesByID(ids []string) ([]ccrow.Volume, error) {
	db := t.reader()
	var rows []ComputeContainerVolume
	err := inChunks(ids, func(chunk []string) error {
		var found []ComputeContainerVolume
		err := t.computeContainerVolumes(db).Where("id IN ?", chunk).Order("id").Find(&found).Error
		rows = append(rows, found...)
		return err
	})
	if err != nil {
		return nil, err
	}
	return loadVolumes(db, rows)
}

// ComputeContainerVolumes lists the tenant's volumes, userID's only when not 0.
func (t *TenantStore) ComputeContainerVolumes(userID uint) ([]ccrow.Volume, error) {
	db := t.reader()
	q := t.computeContainerVolumes(db)
	if userID != 0 {
		q = q.Where("user_id = ?", userID)
	}
	var rows []ComputeContainerVolume
	if err := q.Order("user_id, name").Find(&rows).Error; err != nil {
		return nil, err
	}
	return loadVolumes(db, rows)
}

// resizeComputeContainerVolume is the write of the method of that name.
func (t *TenantStore) resizeComputeContainerVolume(by *Audit, id string, limitBytes int64) error {
	return t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		row, err := t.volumeRow(t.mark(tx), id)
		if err != nil {
			return err
		}
		if !row.State.CanMount() {
			return ccrow.ErrState
		}
		if limitBytes < (ccrow.Volume{Format: row.Format, LimitBytes: row.LimitBytes}).MinLimitBytes() {
			return ccrow.ErrVolumeShrinks
		}
		if err := t.computeContainerVolumes(t.mark(tx)).Where("id = ?", id).Update("limit_bytes", limitBytes).Error; err != nil {
			return err
		}
		mounts, err := volumeMounts(tx, []string{id})
		if err != nil {
			return err
		}
		t.volumeChanged(w, id, row.Name, ccrow.ChangeUpdated)
		if cc := mounts[id]; cc != "" {
			w.then(func() { t.s.computeContainerChanged(t.id, cc, true) })
		}
		return nil
	})
}

// RecordComputeContainerVolumeUsage records what a node measured of a volume.
func (t *TenantStore) RecordComputeContainerVolumeUsage(id string, usedBytes int64, enforced bool, at time.Time) error {
	result := t.computeContainerVolumes(t.db()).Where("id = ?", id).
		Updates(map[string]any{"used_bytes": usedBytes, "enforced": enforced, "measured_at": at.UTC()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ccrow.ErrVolumeMissing
	}
	t.s.publishOwned(t.id, ComputeContainerVolumeTopic, id, ccrow.ChangeUpdated)
	return nil
}

// RemoveComputeContainerVolume removes the row of a volume no compute container
// mounts.
func (t *TenantStore) RemoveComputeContainerVolume(id string) error {
	err := t.db().Transaction(func(tx *gorm.DB) error {
		if _, err := t.volumeRow(t.mark(tx), id); err != nil {
			return err
		}
		refused, err := deleteComputeContainerVolumesTx(tx, []string{id})
		if err != nil {
			return err
		}
		return refused[id]
	})
	if err != nil {
		return err
	}
	t.s.publishOwned(t.id, ComputeContainerVolumeTopic, id, ccrow.ChangeDeleted)
	return nil
}
