package store

import (
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// The platform's views of sets, whichever tenant owns them.

// SetMembersAcrossTenants are the members of the sets ids, by set and in their
// order.
func (s *Store) SetMembersAcrossTenants(ids []string) (map[string][]ccrow.ComputeContainer, error) {
	out := map[string][]ccrow.ComputeContainer{}
	db := acrossTenants(s.reader()).db
	err := inChunks(ids, func(chunk []string) error {
		var rows []ComputeContainer
		if err := db.Where("set_id IN ? AND set_id <> ''", chunk).Order("set_id, set_pos").Find(&rows).Error; err != nil {
			return err
		}
		members, err := loadComputeContainers(db, rows)
		for _, m := range members {
			out[m.Set.ID] = append(out[m.Set.ID], m)
		}
		return err
	})
	return out, err
}

// SetsAcrossTenants are the sets of module that have members.
func (s *Store) SetsAcrossTenants(module string) ([]string, error) {
	var ids []string
	err := acrossTenants(s.reader()).db.Model(&ComputeContainer{}).Distinct("set_id").
		Where("set_id <> '' AND set_module = ?", module).Order("set_id").Pluck("set_id", &ids).Error
	return ids, err
}

// SetNodesAcrossTenants are the nodes with a container on their own network: those
// members of sets have now.
func (s *Store) SetNodesAcrossTenants() ([]uint, error) {
	var ids []uint
	err := acrossTenants(s.reader()).db.Model(&ComputeContainer{}).Distinct("node_id").
		Where("set_id <> '' AND node_id > 0 AND state NOT IN ?", withoutNode).
		Order("node_id").Pluck("node_id", &ids).Error
	return ids, err
}
