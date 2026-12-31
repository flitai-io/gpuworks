package app

import (
	"cmp"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
)

// Even a confirmed engine can have a charge left over from an earlier
// guess. Its PID must not be used as evidence of foreign ownership.
func (u cardUsage) unconfirmedForeign(p proto.CardProcess) bool {
	key := processKey(p)
	return u.guessed[key] || u.own[key]
}

func (u cardUsage) pendingCharges(own processSet) processSet {
	var pending processSet
	for _, p := range u.foreign {
		key := processKey(p)
		if u.unconfirmedForeign(p) && !own[key] {
			if pending == nil {
				pending = make(processSet)
			}
			pending[key] = true
		}
	}
	return pending
}

// A successful root lookup settles the identities of all listed processes.
// Only unresolved charges missing from this partial list remain tentative.
func (u cardUsage) partialGuesses(r cardReading) processSet {
	if r.verified == nil {
		return u.guessed
	}
	pending := u.pendingCharges(nil)
	for _, p := range r.rows {
		delete(pending, processKey(p))
	}
	return pending
}

// Resolve identities before assigning the remaining engine slots.
// A provisional charge is evidence of memory use, not proof of ownership.
func (r cardReading) sharedProcesses(prev cardUsage, charges map[processID]int64, partial bool) (foreign, fresh []proto.CardProcess, own processSet) {
	// A complete read without fresh root evidence can claim only the
	// ordinary worker slots, even if a previous lookup proved more workers.
	previous := prev.own
	if !partial && len(previous) > r.slots {
		previous = nil
	}
	own = make(processSet)
	for _, p := range r.rows {
		key := processKey(p)
		memory, charged := charges[key]
		wasForeign := charged && !prev.unconfirmedForeign(p)
		switch {
		case r.verified != nil:
			// A successful root lookup supersedes both guesses and the
			// previous PID associations, even if none of these PIDs is ours.
			if r.verified[p.PID] {
				own[key] = true
				continue
			}
		case p.PID <= 0:
			// Anonymous rows cannot establish the owner of an engine slot.
		case previous[key] && !prev.guessed[key]:
			own[key] = true
			continue
		case !wasForeign:
			fresh = append(fresh, p)
			continue
		}
		if !partial && wasForeign && p.MemoryBytes <= 0 {
			p.MemoryBytes = memory
		}
		foreign = append(foreign, p)
	}
	return foreign, fresh, own
}

// Candidates fit ordinary worker slots first. If ownership is ambiguous,
// charge the largest amounts to the outside, with unknown above any known
// amount (ADR 0068). With no slots to fill, keep the usual byte order.
func assignWorkerSlots(candidates []proto.CardProcess, free int) (workers, outside []proto.CardProcess) {
	if len(candidates) <= free {
		return candidates, nil
	}
	slices.SortStableFunc(candidates, func(a, b proto.CardProcess) int {
		switch {
		case free > 0 && a.MemoryBytes <= 0 && b.MemoryBytes > 0:
			return 1
		case free > 0 && b.MemoryBytes <= 0 && a.MemoryBytes > 0:
			return -1
		default:
			return cmp.Compare(a.MemoryBytes, b.MemoryBytes)
		}
	})
	return candidates[:free], candidates[free:]
}

// After a restart a saved estimate has no PID. Reuse at most one anonymous
// charge per new estimate of that name, leaving it anonymous until a full
// reading. Actual rows in this list always count separately.
func (prev cardUsage) reuseAnonymousCharges(known map[processID]int64, observed, estimates []proto.CardProcess) {
	remaining := make(map[string]int)
	for _, p := range prev.foreign {
		if p.PID == 0 {
			remaining[p.Name]++
		}
	}
	for _, p := range observed {
		if p.PID == 0 {
			remaining[p.Name]--
		}
	}
	for i, p := range estimates {
		if _, charged := known[processKey(p)]; !charged && remaining[p.Name] > 0 {
			estimates[i].PID = 0
			remaining[p.Name]--
		}
	}
}

// classifyShared returns the outside charge and the identities used to
// reach it. It never edits the previous round or the caller's observations.
func classifyShared(prev cardUsage, r cardReading, partial bool) (foreign []proto.CardProcess, own, guessed processSet) {
	charges := make(map[processID]int64, len(prev.foreign))
	for _, p := range prev.foreign {
		if p.PID > 0 {
			charges[processKey(p)] = p.MemoryBytes
		}
	}
	foreign, fresh, own := r.sharedProcesses(prev, charges, partial)
	if r.verified != nil {
		// PartitionProcessPIDs requires a proven worker for every slot.
		// Carry this proof even if the device list itself is incomplete.
		return foreign, own, nil
	}

	// Confirmed workers can be missing from an incomplete list. Guessed
	// workers are back in fresh above and must not consume a second slot.
	used := len(own)
	if partial {
		used = 0
		for key := range prev.own {
			if !prev.guessed[key] {
				used++
			}
		}
	} else if len(fresh) > 0 && used < r.slots && slices.Contains(prev.foreign, omittedForeignProcesses()) {
		// After overflow even a complete list can contain a foreign PID
		// whose identity was discarded. Don't fill a slot by exclusion
		// until the worker is identified or those candidates disappear.
		used = r.slots
		foreign = append(foreign, omittedForeignProcesses())
	}
	workers, extra := assignWorkerSlots(fresh, max(0, r.slots-used))
	// Reserving a missing worker's slot protects the memory budget, but
	// cannot prove that a new PID isn't that worker after a restart.
	if len(extra) > 0 && len(own) < r.slots {
		guessed = make(processSet, len(fresh))
		for _, p := range fresh {
			guessed[processKey(p)] = true
		}
		if partial {
			prev.reuseAnonymousCharges(charges, foreign, extra)
		}
	}
	foreign = append(foreign, extra...)
	if partial {
		// Fitting a slot on an incomplete list cannot discharge an old
		// guess. Keep its new measurement for the partial merge.
		for _, p := range workers {
			if _, charged := charges[processKey(p)]; charged {
				foreign = append(foreign, p)
			}
		}
		return foreign, prev.own, guessed
	}
	for _, p := range workers {
		own[processKey(p)] = true
	}
	return foreign, own, guessed
}
