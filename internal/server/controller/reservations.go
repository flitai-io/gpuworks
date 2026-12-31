package controller

import (
	"encoding/json"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// reconcilePDReservations maintains a PD deployment's full-card swap GPU
// reservations (ADR 0159):
//   - Releases expired rows immediately (with event).
//   - Releases reservations on any (role, node) that no longer has an unfilled
//     unit waiting to start (unit started, removed, failed over, or drained).
//   - Optionally releases reservations when all unfilled units on (role, node)
//     have exhausted their retry budget (controlled by DeploymentPolicy).
//   - Arms the 10-minute post-release countdown once (freed_at IS NULL -> now)
//     as soon as no card-claiming instance of this deployment still holds any
//     of that (role, node)'s reserved GPUs.
//   - Schedules the next wakeup at the earliest active reservation expiry so
//     expiration is event-driven with zero polling overhead.
func (c *Controller) reconcilePDReservations(dep *store.Deployment, deployment *unitDeployment, match planning.UnitMatch, insts []store.Instance) error {
	rows, err := c.store.PDGPUReservationsForDeployment(dep.ID)
	if err != nil || len(rows) == 0 {
		return err
	}
	now := c.now()
	type roleNode struct {
		role   string
		nodeID uint
	}

	// Track which (role, node) still have unfilled units and whether every
	// unfilled unit on that (role, node) has exhausted retries.
	unfilled := map[roleNode]int{}
	exhausted := map[roleNode]int{}
	for _, slot := range match.Slots {
		if slot.Inst != nil || slot.Unit.Role == "" || len(slot.Unit.Ranks) == 0 || len(slot.Unit.Ranks[0].Nodes) == 0 {
			continue
		}
		node := deployment.nodes[slot.Unit.Ranks[0].Nodes[0]]
		if node == nil {
			continue
		}
		key := roleNode{role: slot.Unit.Role, nodeID: node.ID}
		unfilled[key]++
		if planning.AttemptsExhausted(match.Failed[slot.Key], c.attemptCap()) {
			exhausted[key]++
		}
	}

	// Collect cards currently claimed by any live/leaving instance of this deployment.
	type cardKey struct {
		nodeID uint
		gpuIdx int
	}
	claimed := map[cardKey]bool{}
	for i := range insts {
		in := &insts[i]
		if !proto.InstanceClaimsCards(in.State, in.Phase) {
			continue
		}
		var idxs []int
		if json.Unmarshal([]byte(in.GPUIndexes), &idxs) == nil {
			for _, idx := range idxs {
				claimed[cardKey{nodeID: in.NodeID, gpuIdx: idx}] = true
			}
		}
	}

	byGroup := map[roleNode][]store.PDGPUReservation{}
	for _, r := range rows {
		key := roleNode{role: r.Role, nodeID: r.NodeID}
		byGroup[key] = append(byGroup[key], r)
	}

	releaseOnExhausted := c.store.DeploymentPolicy().ReleasePDReservationOnRetryExhausted()
	var earliest time.Time
	for key, group := range byGroup {
		allExpired := true
		anyExpired := false
		for _, r := range group {
			if !r.ExpiresAt.After(now) {
				anyExpired = true
			} else {
				allExpired = false
			}
		}
		if allExpired {
			if _, err := c.store.ReleasePDGPUReservations(dep.ID, key.role, key.nodeID, "expired"); err != nil {
				return err
			}
			continue
		}
		if unfilled[key] == 0 {
			if _, err := c.store.ReleasePDGPUReservations(dep.ID, key.role, key.nodeID, "unit_removed"); err != nil {
				return err
			}
			continue
		}
		if releaseOnExhausted && exhausted[key] == unfilled[key] {
			if _, err := c.store.ReleasePDGPUReservations(dep.ID, key.role, key.nodeID, "retry_exhausted"); err != nil {
				return err
			}
			continue
		}
		if anyExpired {
			if _, err := c.store.SweepExpiredPDGPUReservations(now); err != nil {
				return err
			}
		}

		// Phase 1 -> Phase 2: once every leaving instance holding any reserved
		// card in this (role, node) group has stopped and been removed, arm
		// the 10-minute post-release timer atomically once (freed_at IS NULL).
		needsArm := false
		anyStillClaimed := false
		for _, r := range group {
			if !r.ExpiresAt.After(now) {
				continue
			}
			if r.FreedAt == nil {
				needsArm = true
			}
			if claimed[cardKey{nodeID: r.NodeID, gpuIdx: r.GPUIndex}] {
				anyStillClaimed = true
			}
		}
		if needsArm && !anyStillClaimed {
			armed, err := c.store.ArmPDGPUReservationsFreed(dep.ID, key.role, key.nodeID, now, store.PDGPUReservationPostReleaseHold)
			if err != nil {
				return err
			}
			if armed > 0 {
				armedExpiry := now.Add(store.PDGPUReservationPostReleaseHold)
				if earliest.IsZero() || armedExpiry.Before(earliest) {
					earliest = armedExpiry
				}
			}
		}
		for _, r := range group {
			if r.ExpiresAt.After(now) && (earliest.IsZero() || r.ExpiresAt.Before(earliest)) {
				earliest = r.ExpiresAt
			}
		}
	}
	if !earliest.IsZero() {
		wait := earliest.Sub(now)
		if wait < time.Second {
			wait = time.Second
		}
		c.q.addAfter(depKey(dep.ID), wait)
	}
	return nil
}
