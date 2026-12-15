package store

import (
	"encoding/json"
	"fmt"
	"slices"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Read a launch snapshot only for rows holding an IPC grant.
const activeNVLinkSpecColumn = "CASE WHEN nvlink_grant_active = 1 THEN spec ELSE '' END AS spec"

func nvlinkConflict(request, owner *Instance) error {
	if request.TenantID != 0 && request.TenantID == owner.TenantID {
		return nvlinkBusy(request.NodeID, owner.DeploymentID)
	}
	return messages.NewProductError(messages.ErrorPDNVLinkOtherTenant, fmt.Sprintf("node %d has a conflicting GPU grant in another tenant", request.NodeID), map[string]any{"node": request.NodeID, "count": 1})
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
	query := acrossTenants(tx).db.Select("ID", "TenantID", "DeploymentID", "NodeID", "GPUIndexes", "GPUIdents", "NVLinkGrantActive", activeNVLinkSpecColumn, "State").Where("node_id = ?", inst.NodeID)
	if !inst.NVLinkGrantActive {
		query = query.Where("nvlink_grant_active = 1")
	} else {
		query = query.Where("nvlink_grant_active = 1 OR (state <> ? AND (state <> ? OR phase = ?))",
			proto.InstStopped, proto.InstFailed, proto.PhaseSleep)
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
			return messages.NewProductError(messages.ErrorPDNVLinkGrantInvalid, "invalid GPU grant for NVLink worker", map[string]any{"worker": inst.UUID})
		}
		for _, id := range incoming {
			if !slices.ContainsFunc(gpus, func(g GPU) bool {
				return byIndex[g.Index] == id && g.UUID != "" && g.CanTakeWork() && !g.HeldOutsidePlatform()
			}) {
				return messages.NewProductError(messages.ErrorPDNVLinkGPUUnavailable, "GPU cannot be granted exclusively for NVLink", map[string]any{"gpu": id})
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
			return nvlinkConflict(inst, &other)
		}
		if slices.ContainsFunc(incoming, func(id string) bool { return slices.Contains(held, id) }) {
			return nvlinkConflict(inst, &other)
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
				return nil, messages.NewProductError(messages.ErrorPDNVLinkGPUUnavailable, "GPU identity cannot be resolved for NVLink", map[string]any{"gpu": idx})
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
		return nil, messages.NewProductError(messages.ErrorPDNVLinkGrantInvalid, "active NVLink grant has no GPU group", map[string]any{"worker": i.UUID})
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

// confirmRetiredNVLinkCleanup releases a grant on a row whose terminal state
// the status update keeps. Call only after the stopped attempt has been checked.
func confirmRetiredNVLinkCleanup(tx *gorm.DB, inst *Instance, status proto.InstanceStatus) (bool, error) {
	if status.State != proto.InstStopped || !inst.NVLinkGrantActive {
		return false, nil
	}
	res := acrossTenants(tx).db.Model(&Instance{}).Where("id = ? AND nvlink_grant_active = ?", inst.ID, true).
		Updates(map[string]any{"nvlink_grant_active": false, "gpu_cleanup_confirmed": true, "container_id": "", "phase": ""})
	return res.RowsAffected != 0, res.Error
}

func checkNVLinkGPURebind(tx *gorm.DB, inst *Instance, rebound, indexes string) error {
	if inst.NVLinkGrantActive {
		return messages.NewProductError(messages.ErrorPDNVLinkRebindRefused, "cannot rebind GPUs while an NVLink grant is active", map[string]any{"worker": inst.UUID})
	}
	next := *inst
	next.GPUIdents = rebound
	next.GPUIndexes = indexes
	return checkNVLinkGrant(tx, &next)
}
