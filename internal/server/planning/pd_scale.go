package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// PDRoleScaleSpec is the optimistic-concurrency count change for one PD role
// in PUT /deployments/{id}/pd/scale (ADR 0159).
type PDRoleScaleSpec struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// PDScaleGrows reports whether scaling current by specs increases total units
// or total GPUs across all roles. Pure scale-downs and card-neutral or
// card-reducing P<->D swaps return false so they remain permitted under a
// platform growth refusal (ADR 0131, ADR 0159).
func PDScaleGrows(current *PDPlacement, specs map[string]PDRoleScaleSpec) bool {
	if current == nil {
		return false
	}
	seen := make(map[string]bool, len(current.Roles)+len(specs))
	for role := range current.Roles {
		seen[role] = true
	}
	for role := range specs {
		seen[role] = true
	}
	beforeUnits, afterUnits := 0, 0
	beforeGPUs, afterGPUs := 0, 0
	for role := range seen {
		cur := len(current.Units(role))
		next := cur
		if spec, ok := specs[role]; ok {
			next = spec.To
		}
		gpusPerUnit := max(current.TP(role), 1) * max(current.PP(role), 1)
		beforeUnits += cur
		afterUnits += next
		beforeGPUs += cur * gpusPerUnit
		afterGPUs += next * gpusPerUnit
	}
	return afterUnits > beforeUnits || afterGPUs > beforeGPUs
}

// ValidatePDScaleRemove validates the explicit remove UUIDs against the
// matched leader slots and shrinking roles, returning the slot indices to
// remove per role.
func ValidatePDScaleRemove(mode pdmode.Mode, specs map[string]PDRoleScaleSpec, remove []string, match UnitMatch) (map[string][]int, error) {
	if len(remove) == 0 {
		return nil, nil
	}
	byUUID := make(map[string]UnitSlot, len(match.Slots))
	for _, slot := range match.Slots {
		if slot.Inst != nil {
			byUUID[slot.Inst.UUID] = slot
		}
	}
	seen := make(map[string]bool, len(remove))
	perRole := map[string][]int{}
	for _, uuid := range remove {
		if uuid == "" || seen[uuid] {
			return nil, messages.NewProductError(messages.ErrorPDScaleRemoveInvalid,
				fmt.Sprintf("invalid or duplicate remove instance %q", uuid),
				map[string]any{"uuid": uuid})
		}
		seen[uuid] = true
		slot, ok := byUUID[uuid]
		if !ok || !mode.HasRole(slot.Unit.Role) {
			return nil, messages.NewProductError(messages.ErrorPDScaleRemoveInvalid,
				fmt.Sprintf("instance %q is not an active removable leader of this deployment", uuid),
				map[string]any{"uuid": uuid})
		}
		spec, ok := specs[slot.Unit.Role]
		if !ok || spec.To >= spec.From {
			return nil, messages.NewProductError(messages.ErrorPDScaleRemoveInvalid,
				fmt.Sprintf("instance %q belongs to role %s which is not scaling down", uuid, slot.Unit.Role),
				map[string]any{"uuid": uuid, "role": slot.Unit.Role})
		}
		perRole[slot.Unit.Role] = append(perRole[slot.Unit.Role], slot.Unit.Index)
		if len(perRole[slot.Unit.Role]) > spec.From-spec.To {
			return nil, messages.NewProductError(messages.ErrorPDScaleRemoveInvalid,
				fmt.Sprintf("too many remove instances for role %s", slot.Unit.Role),
				map[string]any{"uuid": uuid, "role": slot.Unit.Role})
		}
	}
	return perRole, nil
}

// PDScaleVictimCandidate is one slot of a shrinking role ranked by ADR 0159's
// removal priority: unfilled -> not running -> asleep -> fewest in-flight -> newest.
type PDScaleVictimCandidate struct {
	UnitIndex int
	Slot      UnitSlot
	Tier      int
	InFlight  int
}

// RankPDScaleVictims returns every slot of role ordered from first-to-remove
// to last-to-remove (ADR 0159 decision 2).
func RankPDScaleVictims(role string, match UnitMatch, inFlight func(string) int) []PDScaleVictimCandidate {
	var out []PDScaleVictimCandidate
	for _, slot := range match.Slots {
		if slot.Unit.Role != role {
			continue
		}
		c := PDScaleVictimCandidate{UnitIndex: slot.Unit.Index, Slot: slot}
		switch {
		case slot.Inst == nil:
			c.Tier = 0
		case slot.Inst.State != proto.InstRunning:
			c.Tier = 1
		case slot.Inst.SleepLevel > 0 || InstanceSleepIntent(slot.Inst) > 0:
			c.Tier = 2
		default:
			c.Tier = 3
			if inFlight != nil {
				c.InFlight = inFlight(slot.Inst.UUID)
			}
		}
		out = append(out, c)
	}
	slices.SortFunc(out, compareVictimCandidates)
	return out
}

func compareVictimCandidates(a, b PDScaleVictimCandidate) int {
	if a.Tier != b.Tier {
		return a.Tier - b.Tier
	}
	if a.Tier == 3 && a.InFlight != b.InFlight {
		return a.InFlight - b.InFlight
	}
	if a.Slot.Inst != nil && b.Slot.Inst != nil {
		if !a.Slot.Inst.CreatedAt.Equal(b.Slot.Inst.CreatedAt) {
			if a.Slot.Inst.CreatedAt.After(b.Slot.Inst.CreatedAt) {
				return -1
			}
			return 1
		}
		if a.Slot.Inst.ID != b.Slot.Inst.ID {
			if a.Slot.Inst.ID > b.Slot.Inst.ID {
				return -1
			}
			return 1
		}
	}
	return b.UnitIndex - a.UnitIndex
}

// SelectPDScaleVictims chooses shrink units of role to drop, honoring any
// explicitly pinned slot indices first and filling the rest by ADR 0159's
// priority order. It returns the kept units (preserving original order), the
// removed slots, and the active leader UUIDs to mark draining.
func SelectPDScaleVictims(units []PDUnit, role string, shrink int, pinnedSlots []int, match UnitMatch, inFlight func(string) int) (kept []PDUnit, removed []UnitSlot, drainUUIDs []string) {
	if shrink <= 0 {
		return slices.Clone(units), nil, nil
	}
	ranked := RankPDScaleVictims(role, match, inFlight)
	byIdx := make(map[int]UnitSlot, len(ranked))
	for _, c := range ranked {
		byIdx[c.UnitIndex] = c.Slot
	}
	chosen := make(map[int]bool, shrink)
	for _, idx := range pinnedSlots {
		if !chosen[idx] && len(chosen) < shrink {
			chosen[idx] = true
			if slot, ok := byIdx[idx]; ok {
				removed = append(removed, slot)
			}
		}
	}
	for _, c := range ranked {
		if len(chosen) >= shrink {
			break
		}
		if chosen[c.UnitIndex] {
			continue
		}
		chosen[c.UnitIndex] = true
		removed = append(removed, c.Slot)
	}
	kept = make([]PDUnit, 0, max(len(units)-len(chosen), 0))
	for i, u := range units {
		if !chosen[i] {
			kept = append(kept, u)
		}
	}
	for _, slot := range removed {
		if slot.Inst != nil {
			drainUUIDs = append(drainUUIDs, slot.Inst.UUID)
		}
	}
	return kept, removed, drainUUIDs
}

// PreparedPDPlacement is a validated PD placement ready to be written to the
// deployment row alongside draining instances or GPU reservations.
type PreparedPDPlacement struct {
	Next        *PDPlacement
	Mode        pdmode.Mode
	Encoded     string
	NodeIDsJSON string
	Primary     uint
	Grows       bool
}

// PreparePDPlacement validates update against current, checks tenant growth
// eligibility and node constraints, and encodes the new placement JSON without
// writing to the store.
func (s Scaling) PreparePDPlacement(dep *store.Deployment, current *PDPlacement, update PDUpdate) (PreparedPDPlacement, error) {
	applied, err := ApplyPDUpdate(current, dep.Engine, update)
	if err != nil {
		return PreparedPDPlacement{}, scaleErr(ScaleInvalid, err)
	}
	next := applied.Placement
	if err := s.refusePDGrowth(dep, current, next); err != nil {
		return PreparedPDPlacement{}, err
	}
	nodes := map[string]*store.Node{}
	var nodeIDs []uint
	for _, uuid := range next.NodeUUIDs(applied.Mode) {
		node, err := s.Store.NodeWithGPUs(uuid)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return PreparedPDPlacement{}, err
		}
		nodes[uuid] = node
		nodeIDs = append(nodeIDs, node.ID)
	}
	if _, err := ValidatePDNodes(next, applied.Mode, nodes, false); err != nil {
		return PreparedPDPlacement{}, scaleErr(ScaleInvalid, err)
	}
	encoded, err := WithPD(dep.Placement, next)
	if err != nil {
		return PreparedPDPlacement{}, err
	}
	primary := dep.NodeID
	if len(nodeIDs) > 0 {
		primary = nodeIDs[0]
	}
	nodeIDsJSON, _ := json.Marshal(nodeIDs)
	return PreparedPDPlacement{
		Next:        next,
		Mode:        applied.Mode,
		Encoded:     encoded,
		NodeIDsJSON: string(nodeIDsJSON),
		Primary:     primary,
		Grows:       pdUnitsAdded(current, next),
	}, nil
}
