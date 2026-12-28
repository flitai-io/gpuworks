package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// The platform's views of compute containers: administrators' lists and the
// service's queue, idle sweep, node reports and node bodies, which span
// tenants. What the platform then does to one goes through its tenant's handle
// (InTenant(w.TenantID)).

// ListComputeContainersAcrossTenants is TenantStore.ComputeContainers over
// every tenant.
func (s *Store) ListComputeContainersAcrossTenants(f ccrow.Filter) ([]ccrow.ComputeContainer, int64, error) {
	db := s.reader()
	all := func() *gorm.DB { return filterComputeContainers(acrossTenants(db).db.Model(&ComputeContainer{}), f) }
	var total int64
	if err := all().Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []ComputeContainer
	if err := pageComputeContainers(all(), f).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out, err := loadComputeContainers(acrossTenants(db).db, rows)
	return out, total, err
}

// GetComputeContainerAcrossTenants is compute container id whichever tenant owns it.
func (s *Store) GetComputeContainerAcrossTenants(id string) (ccrow.ComputeContainer, error) {
	db := s.reader()
	var row ComputeContainer
	err := acrossTenants(db).db.Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ccrow.ComputeContainer{}, ccrow.ErrNotFound
	}
	if err != nil {
		return ccrow.ComputeContainer{}, err
	}
	return oneComputeContainer(acrossTenants(db).db, row)
}

// WaitingComputeContainersAcrossTenants are the compute containers that wait
// for cards, first come first.
func (s *Store) WaitingComputeContainersAcrossTenants() ([]ccrow.ComputeContainer, error) {
	return s.indexedComputeContainers(whereWaiting, "wait_since, id")
}

// RunningComputeContainersAcrossTenants are the running ones, for the idle sweep.
func (s *Store) RunningComputeContainersAcrossTenants() ([]ccrow.ComputeContainer, error) {
	return s.indexedComputeContainers(whereRunning, "idle_since, id")
}

func (s *Store) indexedComputeContainers(where, order string) ([]ccrow.ComputeContainer, error) {
	db := s.reader()
	var rows []ComputeContainer
	if err := acrossTenants(db).db.Where(where).Order(order).Find(&rows).Error; err != nil {
		return nil, err
	}
	return loadComputeContainers(acrossTenants(db).db, rows)
}

// ApplyComputeContainerReportAcrossTenants applies a node's report of a compute
// container. One of a compute container that is gone, or is not on that node,
// changes nothing.
func (s *Store) ApplyComputeContainerReportAcrossTenants(r ccrow.Report) error {
	var rows []ComputeContainer
	if err := acrossTenants(s.reader()).db.Where("id = ?", r.ID).Find(&rows).Error; err != nil || len(rows) == 0 {
		return err
	}
	if !applyReport(rows[0], r, time.Now().UTC()).changes(rows[0]) {
		return nil
	}
	return s.InTenant(rows[0].TenantID).applyComputeContainerReport(r)
}

// NodeComputeContainersAcrossTenants are the compute containers on node nodeID,
// deleting ones included, with their volumes and their owners' keys. One that
// waits for cards is there too: the node is to keep its container stopped.
func (s *Store) NodeComputeContainersAcrossTenants(nodeID uint) (ccrow.NodeSet, error) {
	db := s.reader()
	set := ccrow.NodeSet{Volumes: map[string]ccrow.Volume{}}
	var rows []ComputeContainer
	if err := acrossTenants(db).db.Where("node_id = ?", nodeID).Order("id").Find(&rows).Error; err != nil {
		return set, err
	}
	var err error
	if set.ComputeContainers, err = loadComputeContainers(acrossTenants(db).db, rows); err != nil {
		return set, err
	}
	var volumeIDs []string
	owners := make([]uint, 0, len(rows))
	for _, r := range rows {
		owners = append(owners, r.UserID)
		if r.VolumeID != "" {
			volumeIDs = append(volumeIDs, r.VolumeID)
		}
	}
	if set.Keys, err = s.SSHKeysOfAccountsAcrossTenants(owners); err != nil {
		return set, err
	}
	err = inChunks(volumeIDs, func(chunk []string) error {
		var volumes []ComputeContainerVolume
		if err := acrossTenants(db).db.Where("id IN ?", chunk).Find(&volumes).Error; err != nil {
			return err
		}
		loaded, err := loadVolumes(db, volumes)
		for _, v := range loaded {
			set.Volumes[v.ID] = v
		}
		return err
	})
	return set, err
}
