package store

import (
	"encoding/json"
	"fmt"
	"slices"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func addNVLinkGrants(db *gorm.DB) error {
	m := db.Migrator()
	if !m.HasTable(&Instance{}) {
		return nil
	}
	for _, field := range []string{"NVLinkCards", "GPUCleanupConfirmed"} {
		if !m.HasColumn(&Instance{}, field) {
			if err := m.AddColumn(&Instance{}, field); err != nil {
				return err
			}
		}
	}
	return db.Exec("CREATE INDEX IF NOT EXISTS idx_instance_nvlink_grant ON instances(node_id) WHERE nvlink_cards <> ''").Error
}

func nvlinkBusy(node, owner uint) error {
	return messages.NewProductError(messages.ErrorPDNVLinkBusy, fmt.Sprintf("node %d has an exclusive GPU grant held by deployment %d", node, owner), map[string]any{"node": node, "deployment": owner})
}

// checkNVLinkGrant runs inside the same writer transaction as every instance
// insert. The first member claims the entire set; each following member keeps
// an identical claim until its agent acknowledges removal. A normal launch
// on a node without any groups only checks the partial index.
func checkNVLinkGrant(tx *gorm.DB, inst *Instance) error {
	var members []Instance
	query := tx.Select("ID", "DeploymentID", "NodeID", "GPUIndexes", "GPUIdents", "NVLinkCards", "State").Where("node_id = ?", inst.NodeID)
	if inst.NVLinkCards == "" {
		query = query.Where("nvlink_cards <> ''")
	} else {
		query = query.Where("nvlink_cards <> '' OR state NOT IN ? OR (state = ? AND gpu_cleanup_confirmed = ?)",
			[]string{proto.InstStopped, proto.InstFailed}, proto.InstFailed, false)
	}
	if err := query.Find(&members).Error; err != nil {
		return err
	}
	if inst.NVLinkCards == "" && len(members) == 0 {
		return nil
	}
	var gpus []GPU
	if err := tx.Where("node_id = ?", inst.NodeID).Find(&gpus).Error; err != nil {
		return err
	}
	byIndex := storedCardIdents(gpus)
	if inst.GPUIdents != "" {
		var indexes []int
		var bound []string
		if err := json.Unmarshal([]byte(inst.GPUIndexes), &indexes); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(inst.GPUIdents), &bound); err != nil {
			return err
		}
		if !slices.Equal(identsForIndexes(indexes, byIndex), bound) {
			return fmt.Errorf("GPU identities on node %d changed before admission", inst.NodeID)
		}
	}
	incoming, err := instanceGrantCards(inst, byIndex)
	if err != nil {
		return err
	}
	var compute []string
	if inst.NVLinkCards != "" {
		own := *inst
		own.NVLinkCards = ""
		compute, err = instanceGrantCards(&own, byIndex)
		if err != nil {
			return err
		}
		if len(incoming) < 2 || len(compute) == 0 || !uniqueGrantCards(incoming) || !uniqueGrantCards(compute) ||
			slices.ContainsFunc(compute, func(id string) bool { return !slices.Contains(incoming, id) }) {
			return fmt.Errorf("invalid NVLink grant for worker %s", inst.UUID)
		}
		for _, id := range incoming {
			if !slices.ContainsFunc(gpus, func(g GPU) bool {
				return byIndex[g.Index] == id && g.UUID != "" && g.CanTakeWork() && !g.HeldOutsidePlatform()
			}) {
				return fmt.Errorf("NVLink GPU %s is unavailable for an exclusive grant", id)
			}
		}
	}
	for _, other := range members {
		held, err := instanceGrantCards(&other, byIndex)
		if err != nil {
			return err
		}
		if inst.NVLinkCards != "" && other.NVLinkCards != "" && inst.DeploymentID == other.DeploymentID {
			if slices.Equal(incoming, held) {
				other.NVLinkCards = ""
				worker, err := instanceGrantCards(&other, byIndex)
				if err != nil {
					return err
				}
				if !slices.ContainsFunc(compute, func(id string) bool { return slices.Contains(worker, id) }) {
					continue
				}
			}
			return nvlinkBusy(inst.NodeID, other.DeploymentID)
		}
		if slices.ContainsFunc(incoming, func(id string) bool { return slices.Contains(held, id) }) {
			return nvlinkBusy(inst.NodeID, other.DeploymentID)
		}
	}
	return nil
}

// instanceGrantCards returns sorted identities, so duplicates are adjacent.
func uniqueGrantCards(sorted []string) bool {
	for i := 1; i < len(sorted); i++ {
		if sorted[i] == sorted[i-1] {
			return false
		}
	}
	return true
}

func instanceGrantCards(inst *Instance, byIndex map[int]string) ([]string, error) {
	raw := inst.NVLinkCards
	if raw == "" {
		raw = inst.GPUIdents
	}
	var ids []string
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &ids); err != nil {
			return nil, err
		}
	}
	if len(ids) == 0 && inst.GPUIndexes != "" {
		var indexes []int
		if err := json.Unmarshal([]byte(inst.GPUIndexes), &indexes); err != nil {
			return nil, err
		}
		for _, idx := range indexes {
			id := byIndex[idx]
			if id == "" {
				return nil, fmt.Errorf("cannot identify GPU %d on node %d", idx, inst.NodeID)
			}
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// ClaimedGPUIndexes includes IPC peers even when the other worker hasn't
// started, has failed, or is waiting for its replacement.
func (i *Instance) ClaimedGPUIndexes(node *Node) []int {
	var own []int
	if err := json.Unmarshal([]byte(i.GPUIndexes), &own); err != nil {
		own = nil
	}
	if i.NVLinkCards == "" || node == nil {
		return own
	}
	var ids []string
	if err := json.Unmarshal([]byte(i.NVLinkCards), &ids); err != nil {
		// Fail closed in the scheduling view too; the writer reports the error.
		ids = nil
	}
	for idx, id := range storedCardIdents(node.GPUs) {
		if len(ids) == 0 || slices.Contains(ids, id) {
			own = append(own, idx)
		}
	}
	slices.Sort(own)
	return slices.Compact(own)
}
