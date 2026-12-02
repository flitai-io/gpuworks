package store

import (
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
)

// AwakeGPUHolders is, for every node, the GPU indexes an awake instance holds:
// lean instance columns, plus card identities for nodes with IPC grants, rank a whole
// candidate pool at once. A sleeping instance keeps only its residue and is
// left out; so are instances that hold nothing any more (stopped, failed). It
// is an approximation for ordering - which candidate to try first - and never
// decides a placement: the scheduler's own ledger does that per node.
func (s *Store) AwakeGPUHolders() (map[uint]map[int]bool, error) {
	// Columns are named by field: GORM spells GPUIndexes' column
	// "gp_uindexes", and a hand-written name is how a query drifts from the
	// entity.
	var rows []Instance
	err := acrossTenants(s.reader()).db.Select("NodeID", "GPUIndexes", "NVLinkGrantActive", activeNVLinkSpecColumn).
		Where("nvlink_grant_active = 1 OR (state NOT IN ? AND sleep_level = 0)", []string{proto.InstStopped, proto.InstFailed}).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	var groupNodes []uint
	for _, r := range rows {
		if r.NVLinkGrantActive {
			groupNodes = append(groupNodes, r.NodeID)
		}
	}
	slices.Sort(groupNodes)
	nodes, err := s.NodesForLabelsByID(slices.Compact(groupNodes), true)
	if err != nil {
		return nil, err
	}
	byID := map[uint]*Node{}
	for i := range nodes {
		byID[nodes[i].ID] = &nodes[i]
	}
	out := map[uint]map[int]bool{}
	for _, r := range rows {
		indexes := r.ClaimedGPUIndexes(byID[r.NodeID])
		if len(indexes) == 0 {
			continue
		}
		if out[r.NodeID] == nil {
			out[r.NodeID] = map[int]bool{}
		}
		for _, index := range indexes {
			out[r.NodeID][index] = true
		}
	}
	return out, nil
}

// SleepingGPUHolders are the instances asleep on their cards (a reported
// sleep level, still holding a claim), lean: node, deployment, cards and
// whether the sleep is held. A sleeper is charged its residue unless a
// placement keeps its whole claim for a request's wake (planning.HeldGPUs).
func (s *Store) SleepingGPUHolders() ([]Instance, error) {
	var rows []Instance
	err := acrossTenants(s.reader()).db.Select("NodeID", "DeploymentID", "GPUIndexes", "SleepHeld").
		Where("state NOT IN ? AND sleep_level > 0", []string{proto.InstStopped, proto.InstFailed}).
		Find(&rows).Error
	return rows, err
}
