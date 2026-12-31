package planning

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// PDScaleReserveResult is the planned full-card P<->D swap output: the updated
// role unit lists, the victim leader UUIDs to mark draining, and the exact GPU
// reservations to write in the same transaction (ADR 0159).
type PDScaleReserveResult struct {
	Roles        map[string]PDRole
	DrainUUIDs   []string
	Reservations []store.PDGPUReservation
}

// victimCardSet describes the whole GPUs one shrinking victim exclusively holds
// and can release for a full-card swap.
type victimCardSet struct {
	slot     UnitSlot
	nodeID   uint
	nodeUUID string
	gpus     []int
	rankPos  int
}

// PlanPDScaleWithReservations is the full-card swap fallback invoked by
// PUT /deployments/{id}/pd/scale when free cards alone cannot place the growing
// role(s) and at least one role is shrinking (ADR 0159 decision 4).
//
// It checks whole-card exclusivity and external lease ownership
// (externalCardLease -> provider.Service.RequiresStopConfirmation). If the
// default priority victims cannot fit the growing units (for example when
// decode TP > prefill TP fragments freed cards across nodes, or a priority
// victim sits on an externally leased node) and `remove` did not pin all
// shrinking slots, it searches for the lowest-disruption feasible victim
// subset that places all new units.
func (s Scaling) PlanPDScaleWithReservations(
	ctx context.Context,
	dep *store.Deployment,
	current *PDPlacement,
	mode pdmode.Mode,
	specs map[string]PDRoleScaleSpec,
	pinnedRemoves map[string][]int,
	match UnitMatch,
	inFlight func(string) int,
	externalCardLease func(context.Context, string) (bool, error),
	expiresAt time.Time,
) (PDScaleReserveResult, error) {
	if dep.VRAMLimitBytes > 0 {
		// Partial/dGPU slices never own whole cards exclusively.
		return PDScaleReserveResult{}, scaleErr(ScaleConflict, UnitPlacementNone(UnitSuggestCounts{}))
	}
	reqs, err := s.Store.DeploymentRequirements(dep.ID)
	if err != nil {
		return PDScaleReserveResult{}, err
	}

	// Load base fleet facts and this deployment's instances once (never inside
	// the victim-choice loop) so a swap search does not repeat fleet-wide DB
	// scans per choice.
	baseFacts, err := LoadUnitSuggestFacts(s.Store, s.Resolve, dep, reqs, nil, s.Online, s.UCXNetlinkHang, 1, 1)
	if err != nil {
		return PDScaleReserveResult{}, err
	}
	baseFacts.PeerMemory = mode.PeerMemory
	baseFacts.RuntimeFeature = mode.RuntimeFeature
	baseFacts.UCXNetlinkAffects = mode.UCXNetlinkAffects()

	depInsts, err := s.Store.InstancesForDeployment(dep.ID)
	if err != nil {
		return PDScaleReserveResult{}, err
	}

	nodeByID := make(map[uint]*store.Node, len(baseFacts.Nodes))
	nodeByUUID := make(map[string]*store.Node, len(baseFacts.Nodes))
	for i := range baseFacts.Nodes {
		n := &baseFacts.Nodes[i]
		nodeByID[n.ID] = n
		nodeByUUID[n.UUID] = n
	}

	// Build node UUID lookup and check exclusivity + external leases for every
	// candidate slot in shrinking roles.
	nodeInstsCache := map[uint][]store.Instance{}
	nodeClaimsCache := map[uint]map[int]string{}
	leasedCache := map[string]bool{}
	var leasedNodeName string
	var pinnedLeasedNode string

	nodeUUIDOf := func(nodeID uint) string {
		if n := nodeByID[nodeID]; n != nil {
			return n.UUID
		}
		if n, err := s.Store.NodeByID(nodeID); err == nil && n != nil {
			nodeByID[nodeID] = n
			return n.UUID
		}
		return ""
	}
	healthyOwnedGPUs := func(nodeID uint, gpus []int) []int {
		n := nodeByID[nodeID]
		if n == nil {
			return nil
		}
		healthy := map[int]bool{}
		for _, g := range n.OwnedGPUs() {
			if n.CardTakesWork(g) {
				healthy[g.Index] = true
			}
		}
		var out []int
		for _, idx := range gpus {
			if healthy[idx] {
				out = append(out, idx)
			}
		}
		return out
	}
	isExternallyLeased := func(nodeUUID string) (bool, error) {
		if externalCardLease == nil || nodeUUID == "" {
			return false, nil
		}
		if v, ok := leasedCache[nodeUUID]; ok {
			return v, nil
		}
		v, err := externalCardLease(ctx, nodeUUID)
		if err != nil {
			return false, err
		}
		leasedCache[nodeUUID] = v
		if v && leasedNodeName == "" {
			leasedNodeName = nodeUUID
		}
		return v, nil
	}
	exclusiveGPUs := func(inst *store.Instance) ([]int, bool, bool, error) {
		if inst == nil {
			return nil, false, false, nil
		}
		gpus := healthyOwnedGPUs(inst.NodeID, parseInts(inst.GPUIndexes))
		if len(gpus) == 0 {
			return nil, false, false, nil
		}
		nu := nodeUUIDOf(inst.NodeID)
		leased, err := isExternallyLeased(nu)
		if err != nil {
			return nil, false, false, err
		}
		if leased {
			return nil, false, true, nil
		}
		// Fail closed: exclusivity requires inspecting node instances and
		// compute-container card claims so shared cards are never reserved.
		nr, hasInsts := s.Store.(interface {
			InstancesForNode(nodeID uint) ([]store.Instance, error)
		})
		cr, hasClaims := s.Store.(CardClaimReader)
		if !hasInsts || !hasClaims {
			return nil, false, false, nil
		}
		insts, cached := nodeInstsCache[inst.NodeID]
		if !cached {
			insts, err = nr.InstancesForNode(inst.NodeID)
			if err != nil {
				return nil, false, false, err
			}
			nodeInstsCache[inst.NodeID] = insts
		}
		for i := range insts {
			other := &insts[i]
			if other.UUID == inst.UUID || !proto.InstanceClaimsCards(other.State, other.Phase) {
				continue
			}
			otherGPUs := parseInts(other.GPUIndexes)
			for _, g := range gpus {
				if slices.Contains(otherGPUs, g) {
					return nil, false, false, nil
				}
			}
		}
		claims, cached := nodeClaimsCache[inst.NodeID]
		if !cached {
			claims, err = cr.CardClaimsForNode(inst.NodeID)
			if err != nil {
				return nil, false, false, err
			}
			nodeClaimsCache[inst.NodeID] = claims
		}
		for _, g := range gpus {
			if _, held := claims[g]; held {
				return nil, false, false, nil
			}
		}
		return gpus, true, false, nil
	}

	// Collect ranked candidates per shrinking role.
	var shrinkRoles []string
	rankedByRole := map[string][]PDScaleVictimCandidate{}
	eligibleByKey := map[string]victimCardSet{} // key: "role/unitIdx"
	for _, role := range mode.Roles {
		spec, ok := specs[role]
		if !ok || spec.To >= spec.From {
			continue
		}
		shrinkRoles = append(shrinkRoles, role)
		ranked := RankPDScaleVictims(role, match, inFlight)
		rankedByRole[role] = ranked
		pinnedSet := map[int]bool{}
		for _, idx := range pinnedRemoves[role] {
			pinnedSet[idx] = true
		}
		for pos, c := range ranked {
			if c.Slot.Inst == nil || c.Slot.Unit.MultiNode() {
				continue
			}
			gpus, ok, leased, err := exclusiveGPUs(c.Slot.Inst)
			if err != nil {
				return PDScaleReserveResult{}, err
			}
			if leased && pinnedSet[c.UnitIndex] && pinnedLeasedNode == "" {
				pinnedLeasedNode = nodeUUIDOf(c.Slot.Inst.NodeID)
			}
			if ok {
				eligibleByKey[fmt.Sprintf("%s/%d", role, c.UnitIndex)] = victimCardSet{
					slot:     c.Slot,
					nodeID:   c.Slot.Inst.NodeID,
					nodeUUID: nodeUUIDOf(c.Slot.Inst.NodeID),
					gpus:     gpus,
					rankPos:  pos,
				}
			}
		}
	}

	// Build growing role needs.
	var needs []PDRoleNeed
	for _, role := range mode.Roles {
		spec, ok := specs[role]
		if !ok || spec.To <= spec.From {
			continue
		}
		needs = append(needs, PDRoleNeed{
			Role:  role,
			Units: spec.To - spec.From,
			GPUs:  current.RankGPUs(role, PDUnit{}),
		})
	}
	if len(needs) == 0 || len(shrinkRoles) == 0 {
		return PDScaleReserveResult{}, scaleErr(ScaleConflict, UnitPlacementNone(UnitSuggestCounts{}))
	}

	// Generate candidate victim index selections per shrinking role:
	// first the default priority selection, then co-located eligible subsets
	// (ordered by lowest rank-position disruption score).
	choices := generateVictimChoices(shrinkRoles, specs, pinnedRemoves, rankedByRole, eligibleByKey, 64)

	strategy := dep.PlacementStrategy
	if mode.SameNode {
		strategy = store.PlacementBinpack
	}

	var lastCounts UnitSuggestCounts
	for _, choice := range choices {
		res, counts, ok := tryReserveChoice(dep, current, mode, baseFacts, depInsts, nodeByID, nodeByUUID, specs, needs, choice, match, eligibleByKey, strategy, expiresAt)
		lastCounts = counts
		if ok {
			return res, nil
		}
	}

	if pinnedLeasedNode != "" {
		leasedNodeName = pinnedLeasedNode
	}
	if leasedNodeName != "" && (len(eligibleByKey) == 0 || pinnedLeasedNode != "") {
		return PDScaleReserveResult{}, scaleErr(ScaleConflict,
			messages.NewProductError(messages.ErrorPDScaleReserveExternalLease,
				fmt.Sprintf("cannot reserve GPUs on externally leased node %s for a full-card PD swap", leasedNodeName),
				map[string]any{"node": leasedNodeName}))
	}
	return PDScaleReserveResult{}, scaleErr(ScaleConflict, UnitPlacementNone(lastCounts))
}

func tryReserveChoice(
	dep *store.Deployment,
	current *PDPlacement,
	mode pdmode.Mode,
	baseFacts UnitSuggestFacts,
	depInsts []store.Instance,
	nodeByID map[uint]*store.Node,
	nodeByUUID map[string]*store.Node,
	specs map[string]PDRoleScaleSpec,
	needs []PDRoleNeed,
	choice map[string][]int,
	match UnitMatch,
	eligibleByKey map[string]victimCardSet,
	strategy store.PlacementStrategy,
	expiresAt time.Time,
) (PDScaleReserveResult, UnitSuggestCounts, bool) {
	fixed := map[string][]PDUnit{}
	var drainUUIDs []string
	drainSet := map[string]bool{}
	// freedByNode maps nodeID -> ordered list of healthy eligible GPU indexes freed by this choice.
	freedByNode := map[uint][]int{}

	slotsByRoleIdx := map[string]UnitSlot{}
	for _, slot := range match.Slots {
		slotsByRoleIdx[fmt.Sprintf("%s/%d", slot.Unit.Role, slot.Unit.Index)] = slot
	}

	for _, role := range mode.Roles {
		curUnits := current.Units(role)
		removedSet := map[int]bool{}
		for _, idx := range choice[role] {
			removedSet[idx] = true
			key := fmt.Sprintf("%s/%d", role, idx)
			if slot, ok := slotsByRoleIdx[key]; ok && slot.Inst != nil {
				drainUUIDs = append(drainUUIDs, slot.Inst.UUID)
				drainSet[slot.Inst.UUID] = true
			}
			if vcs, ok := eligibleByKey[key]; ok {
				freedByNode[vcs.nodeID] = append(freedByNode[vcs.nodeID], vcs.gpus...)
			}
		}
		var kept []PDUnit
		for i, u := range curUnits {
			if !removedSet[i] {
				kept = append(kept, u)
			}
		}
		fixed[role] = kept
	}
	if len(freedByNode) == 0 {
		return PDScaleReserveResult{}, UnitSuggestCounts{}, false
	}

	leaders, claimed := computeClaimedAndLeaders(nodeByID, depInsts, ListedPDRanks(current, fixed), drainSet)

	facts := baseFacts
	facts.Claimed = claimed
	facts.Leaders = leaders

	// Snapshot originally-free healthy GPU count per node before releasing victim cards.
	origFreeCount := make(map[uint]int, len(facts.Nodes))
	for i := range facts.Nodes {
		n := &facts.Nodes[i]
		origFree := FreeHealthyGPUs(n, facts.Held[n.ID]) - facts.Claimed[n.UUID]
		if origFree < 0 {
			origFree = 0
		}
		origFreeCount[n.ID] = origFree
	}

	// Temporarily release the chosen victims' healthy eligible cards from facts.Held.
	heldCopy := make(map[uint]map[int]bool, len(facts.Held))
	for nid, m := range facts.Held {
		heldCopy[nid] = maps.Clone(m)
	}
	for nid, gpus := range freedByNode {
		if m := heldCopy[nid]; m != nil {
			for _, g := range gpus {
				delete(m, g)
			}
		}
	}
	facts.Held = heldCopy

	chosen, counts, ok := ChoosePDUnits(facts, needs, fixed, strategy, func(map[string][]PDUnit) string { return "" })
	if !ok {
		return PDScaleReserveResult{}, counts, false
	}

	// Build reservations for newly added units that rely on freed victim GPUs.
	availOrigFree := maps.Clone(origFreeCount)
	availFreed := make(map[uint][]int, len(freedByNode))
	for nid, gpus := range freedByNode {
		sorted := slices.Clone(gpus)
		slices.Sort(sorted)
		availFreed[nid] = slices.Compact(sorted)
	}

	var reservations []store.PDGPUReservation
	for _, need := range needs {
		role := need.Role
		existingCount := len(fixed[role])
		newUnits := chosen[role][existingCount:]
		for _, u := range newUnits {
			node := nodeByUUID[u.NodeUUID]
			if node == nil {
				return PDScaleReserveResult{}, counts, false
			}
			want := need.GPUs
			if free := availOrigFree[node.ID]; free > 0 {
				takeFree := min(free, want)
				availOrigFree[node.ID] -= takeFree
				want -= takeFree
			}
			if want > 0 {
				pool := availFreed[node.ID]
				if len(pool) < want {
					return PDScaleReserveResult{}, counts, false
				}
				for _, gIdx := range pool[:want] {
					reservations = append(reservations, store.PDGPUReservation{
						DeploymentID: dep.ID,
						Role:         role,
						NodeID:       node.ID,
						GPUIndex:     gIdx,
						ExpiresAt:    expiresAt.UTC(),
					})
				}
				availFreed[node.ID] = pool[want:]
			}
		}
	}

	nextRoles := make(map[string]PDRole, len(specs))
	for role := range specs {
		r := current.Roles[role]
		r.Units = chosen[role]
		nextRoles[role] = r
	}
	return PDScaleReserveResult{
		Roles:        nextRoles,
		DrainUUIDs:   drainUUIDs,
		Reservations: reservations,
	}, counts, true
}

// generateVictimChoices produces candidate victim index selections: always
// starting with the default priority selection, followed by same-node
// consolidating subsets on eligible nodes ordered by lowest rank disruption.
func generateVictimChoices(
	shrinkRoles []string,
	specs map[string]PDRoleScaleSpec,
	pinnedRemoves map[string][]int,
	rankedByRole map[string][]PDScaleVictimCandidate,
	eligibleByKey map[string]victimCardSet,
	limit int,
) []map[string][]int {
	// Default choice: pinned + top-ranked slots per shrinking role.
	def := make(map[string][]int, len(shrinkRoles))
	for _, role := range shrinkRoles {
		shrink := specs[role].From - specs[role].To
		picked := slices.Clone(pinnedRemoves[role])
		seen := map[int]bool{}
		for _, idx := range picked {
			seen[idx] = true
		}
		for _, c := range rankedByRole[role] {
			if len(picked) >= shrink {
				break
			}
			if !seen[c.UnitIndex] {
				seen[c.UnitIndex] = true
				picked = append(picked, c.UnitIndex)
			}
		}
		def[role] = picked
	}
	out := []map[string][]int{def}

	// Single shrinking role co-location search (covers 99.9% of PD swaps: P->D or D->P).
	if len(shrinkRoles) == 1 {
		role := shrinkRoles[0]
		shrink := specs[role].From - specs[role].To
		pinned := slices.Clone(pinnedRemoves[role])
		needMore := shrink - len(pinned)
		if needMore <= 0 {
			return out
		}
		pinnedSet := map[int]bool{}
		for _, idx := range pinned {
			pinnedSet[idx] = true
		}
		// Collect eligible unpinned candidates grouped by nodeID.
		var eligible []victimCardSet
		byNode := map[uint][]victimCardSet{}
		for _, c := range rankedByRole[role] {
			if pinnedSet[c.UnitIndex] {
				continue
			}
			if vcs, ok := eligibleByKey[fmt.Sprintf("%s/%d", role, c.UnitIndex)]; ok {
				eligible = append(eligible, vcs)
				byNode[vcs.nodeID] = append(byNode[vcs.nodeID], vcs)
			}
		}
		if len(eligible) < needMore {
			return out
		}
		type scored struct {
			idxs  []int
			score int
		}
		var alts []scored
		// Strategy A: consolidate victims on one node when possible (solves D_tp > P_tp!).
		for _, group := range byNode {
			if len(group) >= needMore {
				idxs := slices.Clone(pinned)
				score := 0
				for i := 0; i < needMore; i++ {
					idxs = append(idxs, group[i].slot.Unit.Index)
					score += group[i].rankPos
				}
				alts = append(alts, scored{idxs: idxs, score: score})
			}
		}
		// Strategy B: lowest-disruption purely eligible subset (skips leased/unfilled victims).
		{
			idxs := slices.Clone(pinned)
			score := 0
			for i := 0; i < needMore; i++ {
				idxs = append(idxs, eligible[i].slot.Unit.Index)
				score += eligible[i].rankPos
			}
			alts = append(alts, scored{idxs: idxs, score: score})
		}
		slices.SortFunc(alts, func(a, b scored) int {
			if a.score != b.score {
				return a.score - b.score
			}
			return slices.Compare(a.idxs, b.idxs)
		})
		seenKey := map[string]bool{sortedIntsKey(def[role]): true}
		for _, alt := range alts {
			if len(out) >= limit {
				break
			}
			k := sortedIntsKey(alt.idxs)
			if seenKey[k] {
				continue
			}
			seenKey[k] = true
			out = append(out, map[string][]int{role: alt.idxs})
		}
	}
	return out
}

func computeClaimedAndLeaders(nodeByID map[uint]*store.Node, insts []store.Instance, listed []ListedRank, excludeUUIDs map[string]bool) (leaders map[string]bool, claimed map[string]int) {
	holding := map[string]int{}
	for _, inst := range insts {
		if excludeUUIDs[inst.UUID] {
			continue
		}
		if inst.State != proto.InstStopped && inst.State != proto.InstFailed && inst.SleepLevel == 0 {
			if n := nodeByID[inst.NodeID]; n != nil {
				holding[n.UUID]++
			}
		}
	}
	leaders, claimed = map[string]bool{}, map[string]int{}
	for _, rank := range listed {
		if rank.NodeUUID == "" {
			continue
		}
		if rank.Leader {
			leaders[rank.NodeUUID] = true
		}
		if holding[rank.NodeUUID] > 0 {
			holding[rank.NodeUUID]--
			continue
		}
		claimed[rank.NodeUUID] += rank.GPUs
	}
	return leaders, claimed
}

func sortedIntsKey(vals []int) string {
	cp := slices.Clone(vals)
	slices.Sort(cp)
	return fmt.Sprint(cp)
}
