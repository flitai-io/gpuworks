package store

import (
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// ComputeContainerVolumeTopic is the bus topic of data volume changes; the key is the
// volume's ID.
const ComputeContainerVolumeTopic = "compute_container_volume"

// volumeMounts is which compute container mounts each of the volumes ids; which one
// does is recorded on the compute container only.
func volumeMounts(db *gorm.DB, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	err := inChunks(ids, func(chunk []string) error {
		var rows []ComputeContainer
		if err := acrossTenants(db).db.Select("id", "volume_id").Where("volume_id IN ? AND volume_id <> ''", chunk).Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			out[r.VolumeID] = r.ID
		}
		return nil
	})
	return out, err
}

func loadVolumes(db *gorm.DB, rows []ComputeContainerVolume) ([]ccrow.Volume, error) {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	mounts, err := volumeMounts(db, ids)
	if err != nil {
		return nil, err
	}
	out := make([]ccrow.Volume, len(rows))
	for i, r := range rows {
		out[i] = ccrow.Volume{ID: r.ID, TenantID: uint(r.TenantID), UserID: r.UserID, Name: r.Name, StorageID: r.StorageID,
			NodeID: r.NodeID, Format: r.Format, LimitBytes: r.LimitBytes, CreatedAt: r.CreatedAt, UsedBytes: r.UsedBytes, MeasuredAt: r.MeasuredAt,
			Enforced: r.Enforced, State: r.State, PurgeAt: r.PurgeAt, ComputeContainerID: mounts[r.ID]}
	}
	return out, nil
}

// deleteComputeContainerVolumesTx removes the rows of the volumes ids that no
// compute container mounts and answers the refusal of each one kept.
func deleteComputeContainerVolumesTx(tx *gorm.DB, ids []string) (map[string]error, error) {
	mounts, err := volumeMounts(tx, ids)
	if err != nil {
		return nil, err
	}
	refused := map[string]error{}
	var gone []string
	for _, id := range ids {
		if mounts[id] == "" {
			gone = append(gone, id)
			continue
		}
		refused[id] = &InUseError{Code: messages.ErrorComputeContainerVolumeInUse,
			Referrers: []ReferrerGroup{{Kind: "compute_container", Count: 1}},
			Fallback:  "a compute container mounts the volume", Err: ccrow.ErrVolumeInUse}
	}
	return refused, inChunks(gone, func(chunk []string) error {
		return acrossTenants(tx).db.Where("id IN ?", chunk).Delete(&ComputeContainerVolume{}).Error
	})
}

// GetComputeContainerVolumeAcrossTenants is volume id whoever owns it
// (ccrow.ErrVolumeMissing).
func (s *Store) GetComputeContainerVolumeAcrossTenants(id string) (ccrow.Volume, error) {
	db := s.reader()
	var rows []ComputeContainerVolume
	if err := acrossTenants(db).db.Where("id = ?", id).Find(&rows).Error; err != nil {
		return ccrow.Volume{}, err
	}
	if len(rows) == 0 {
		return ccrow.Volume{}, ccrow.ErrVolumeMissing
	}
	out, err := loadVolumes(db, rows)
	if err != nil {
		return ccrow.Volume{}, err
	}
	return out[0], nil
}

// ListComputeContainerVolumesAcrossTenants are every tenant's volumes.
func (s *Store) ListComputeContainerVolumesAcrossTenants() ([]ccrow.Volume, error) {
	db := s.reader()
	var rows []ComputeContainerVolume
	if err := acrossTenants(db).db.Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return loadVolumes(db, rows)
}
