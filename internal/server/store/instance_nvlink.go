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
	for _, field := range []string{"NVLinkGrantActive", "GPUCleanupConfirmed"} {
		if !m.HasColumn(&Instance{}, field) {
			if err := m.AddColumn(&Instance{}, field); err != nil {
				return err
			}
		}
	}
	return db.Exec("CREATE INDEX IF NOT EXISTS idx_instance_nvlink_active ON instances(node_id) WHERE nvlink_grant_active = 1").Error
}

// Older preview builds also stored the grant in a separate column. Preserve
// only outstanding grants: a stopped worker still has its original launch.
func migratePreviewNVLinkGrants(db *gorm.DB) error {
	if !db.Migrator().HasColumn(&Instance{}, "nvlink_cards") {
		return nil
	}
	if err := addNVLinkGrants(db); err != nil {
		return err
	}
	var rows []struct {
		ID          uint
		Spec        string
		NVLinkCards string `gorm:"column:nvlink_cards"`
	}
	if err := db.Table("instances").Select("id, spec, nvlink_cards").
		Where("nvlink_cards <> ''").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var grant []string
		if err := json.Unmarshal([]byte(row.NVLinkCards), &grant); err != nil {
			return fmt.Errorf("read NVLink grant for instance %d: %w", row.ID, err)
		}
		inst := Instance{DesiredStateJSON: row.Spec}
		spec, err := inst.DesiredState()
		if err != nil {
			return err
		}
		if slices.Equal(grant, spec.NVLinkCards) {
			continue
		}
		spec.NVLinkCards = grant
		raw, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		if err := db.Model(&Instance{}).Where("id = ?", row.ID).Update("spec", string(raw)).Error; err != nil {
			return err
		}
	}
	if err := db.Exec("UPDATE instances SET nvlink_grant_active = 1 WHERE nvlink_cards <> ''").Error; err != nil {
		return err
	}
	if err := db.Exec("DROP INDEX IF EXISTS idx_instance_nvlink_grant").Error; err != nil {
		return err
	}
	return dropColumn(db, "instances", "nvlink_cards")
}

// Read a launch snapshot only for rows holding an IPC grant.
const activeNVLinkSpecColumn = "CASE WHEN nvlink_grant_active = 1 THEN spec ELSE '' END AS spec"

func nvlinkBusy(node, owner uint) error {
	return messages.NewProductError(messages.ErrorPDNVLinkBusy, fmt.Sprintf("node %d has an exclusive GPU grant held by deployment %d", node, owner), map[string]any{"node": node, "deployment": owner})
}

// checkNVLinkGrant runs inside the same writer transaction as every instance
// insert. The first member claims the entire set; each following member keeps
// an identical claim until its agent acknowledges removal. A normal launch
// on a node without any groups only checks the partial index.
func checkNVLinkGrant(tx *gorm.DB, inst *Instance) error {
	var members []Instance
	query := tx.Select("ID", "DeploymentID", "NodeID", "GPUIndexes", "GPUIdents", "NVLinkGrantActive", activeNVLinkSpecColumn, "State").Where("node_id = ?", inst.NodeID)
	if !inst.NVLinkGrantActive {
		query = query.Where("nvlink_grant_active = 1")
	} else {
		query = query.Where("nvlink_grant_active = 1 OR state NOT IN ? OR (state = ? AND gpu_cleanup_confirmed = ?)",
			[]string{proto.InstStopped, proto.InstFailed}, proto.InstFailed, false)
	}
	if err := query.Find(&members).Error; err != nil {
		return err
	}
	if !inst.NVLinkGrantActive && len(members) == 0 {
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
	if inst.NVLinkGrantActive {
		own := *inst
		own.NVLinkGrantActive = false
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
		if inst.NVLinkGrantActive && other.NVLinkGrantActive && inst.DeploymentID == other.DeploymentID {
			if slices.Equal(incoming, held) {
				other.NVLinkGrantActive = false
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
	if inst.NVLinkGrantActive {
		ids, err := inst.nvlinkGrantCards()
		slices.Sort(ids)
		return ids, err
	}
	raw := inst.GPUIdents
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

func (i *Instance) nvlinkGrantCards() ([]string, error) {
	spec, err := i.DesiredState()
	if err != nil {
		return nil, err
	}
	if len(spec.NVLinkCards) < 2 {
		return nil, fmt.Errorf("instance %s has an active NVLink grant without a GPU group", i.UUID)
	}
	return spec.NVLinkCards, nil
}

// ClaimedGPUIndexes includes IPC peers even when the other worker hasn't
// started, has failed, or is waiting for its replacement.
func (i *Instance) ClaimedGPUIndexes(node *Node) []int {
	var own []int
	if err := json.Unmarshal([]byte(i.GPUIndexes), &own); err != nil {
		own = nil
	}
	if !i.NVLinkGrantActive || node == nil {
		return own
	}
	// An unreadable active grant reserves the whole node in this advisory view;
	// the admission transaction reports the error.
	ids, err := i.nvlinkGrantCards()
	for idx, id := range storedCardIdents(node.GPUs) {
		if err != nil || slices.Contains(ids, id) {
			own = append(own, idx)
		}
	}
	slices.Sort(own)
	return slices.Compact(own)
}
