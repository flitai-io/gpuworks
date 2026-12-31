package app

import (
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/agent/slurm"
	"gpuworks.ai/gpuworks/internal/proto"
)

// A report replaces the server's last occupancy. Sending an empty answer
// after an unsuccessful query would make a busy card available for work.
type cardOccupancy struct {
	vfMaintenance
	mu     sync.Mutex
	byCard map[string]cardUsage
	// Device indexes can drift. Remember the identity from the last probe
	// for instances deployed without hardware bindings.
	identOfIndex map[int]string
	// The runtime or Slurm supplies external holders independently of
	// device processes. These records never enter the process state file.
	external              map[string][]proto.CardProcess
	slurm                 atomic.Pointer[slurm.Leaser]
	computeContainerCards atomic.Pointer[computeContainerCardsReader]
	path                  string
	bootTime              func() time.Time
	// Retry a failed snapshot even if subsequent reports are identical.
	savePending bool
}

// cardUsage is a single card's last decision. Maps and slices are immutable
// once published. Only the outside charge survives an agent restart.
type cardUsage struct {
	foreign      []proto.CardProcess
	freeRounds   int
	lastFreeAt   time.Time
	own, guessed processSet
	shared       bool
	// Workers that can be recognized after their instance leaves.
	engines processSet
	held    bool
	leftAt  time.Time
}

// update is the only writer during reporting. The vendor query and runtime
// lookups have already completed. All cards in the report and the file see
// the same decisions, including the certainty of each process identity.
func (o *cardOccupancy) update(gpus []proto.GPUInfo, round occupancyRound) map[string]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	previous := o.byCard
	next := make(map[string]cardUsage, len(gpus))
	skipped := make(map[string]string)
	for i := range gpus {
		card := &gpus[i]
		if !accelerator.CardUsable(card.Ownership) {
			continue
		}
		id := accelerator.CardIdent(card.UUID, card.PCIeBDF)
		prev := previous[id]
		u, code := round.decide(i, round.atQuery(id, prev))
		if code != "" {
			skipped[id] = code
		}
		// The report is extended with runtime holders after this step.
		card.ForeignProcesses = slices.Clone(u.foreign)
		if id != "" {
			next[id] = u
			if !sameProcesses(prev.foreign, u.foreign) {
				logOccupancyChange(id, u, round)
			}
		}
	}
	round.keepMissing(next, previous)
	o.byCard = next
	o.saveLocked(previous)
	return skipped
}

// Even a missing device may have been held when an old list was
// collected. Keep its departure barrier until it can be examined. On an
// incomplete poll also keep all prior charges and release counts.
func (round occupancyRound) keepMissing(next, previous map[string]cardUsage) {
	for id, u := range previous {
		if _, seen := next[id]; seen {
			continue
		}
		u = round.atQuery(id, u)
		if round.readings == nil || round.list.Partial {
			next[id] = u
		} else if u.held {
			next[id] = cardUsage{held: true, leftAt: u.leftAt}
		}
	}
	if round.beforeKnown {
		for id, slots := range round.before {
			if _, seen := next[id]; !seen && slots > 0 {
				next[id] = cardUsage{held: true}
			}
		}
	}
}

func (round occupancyRound) atQuery(id string, u cardUsage) cardUsage {
	if !round.beforeKnown {
		return u
	}
	return u.withHolders(round.before[id] > 0, round.asked)
}

// A skipped reading must not be counted as an idle reading on this card.
func (round occupancyRound) decide(i int, prev cardUsage) (cardUsage, string) {
	if round.readings == nil {
		return prev, round.skipCode
	}
	r := round.readings[i]
	if r.skipped || (r.slots == 0 && prev.listPredatesLeaving(round.listed)) {
		return prev, proto.CardCheckSkipUnavailable
	}
	at := round.list.At
	if at.IsZero() {
		at = round.list.Began
	}
	return nextCardUsage(prev, r, round.list.Partial, at), round.skipCode
}

// nextCardUsage evaluates one reading without touching the old state.
// A partial observation can add evidence, but cannot prove a departure,
// advance release rounds, or establish new ownership by exclusion.
func nextCardUsage(prev cardUsage, r cardReading, partial bool, at time.Time) cardUsage {
	next := prev
	var outside []proto.CardProcess
	switch {
	case r.sleeping:
		own := make(processSet)
		for _, p := range r.rows {
			if p.PID > 0 && r.sleepPIDs[p.PID] {
				own[processKey(p)] = true
			} else {
				outside = append(outside, p)
			}
		}
		if !partial {
			next.own, next.guessed, next.shared = own, nil, false
		}
	case r.slots == 0:
		outside = r.rows
		if !partial {
			next.held, next.leftAt = false, time.Time{}
			next.engines = engineProcesses(r.rows, &prev)
			next.own, next.guessed, next.shared = nil, nil, false
			if len(outside) == 0 && prev.onlyLeavingEngines() {
				next.foreign, next.freeRounds = nil, 0
				return next
			}
		}
	case r.partition || prev.shared || len(prev.foreign) > 0:
		outside, next.own, next.guessed = classifyShared(prev, r, partial)
		if !partial {
			next.shared, next.engines = true, nil
		}
	default:
		if !partial {
			next.engines = engineProcesses(r.rows, nil)
		}
	}

	switch {
	case len(outside) > 0:
		next.freeRounds = 0
		next.foreign = outside
		if partial {
			next.foreign = mergePartialProcesses(prev.foreign, outside)
		}
	case !partial && len(prev.foreign) > 0:
		// A cached empty result is one observation, however often it is
		// served. Untimed listers still provide one reading per call.
		if at.IsZero() || at.After(prev.lastFreeAt) {
			next.freeRounds++
			next.lastFreeAt = at
		}
		if next.freeRounds >= occupancyReleaseRounds {
			next.foreign, next.freeRounds = nil, 0
		} else {
			// A complete read can settle an engine's ownership before
			// the old charge expires. Only absent, unresolved charges
			// still need reconsideration on the next reading.
			next.guessed = prev.pendingCharges(next.own)
		}
	}
	if partial {
		next.limitPartialHistory(prev.partialGuesses(r))
	}
	return next
}

func logOccupancyChange(id string, u cardUsage, round occupancyRound) {
	if len(u.foreign) == 0 {
		slog.Info("card no longer in use outside the platform", "card", id)
		return
	}
	args := []any{"card", id, "processes", len(u.foreign)}
	if round.list.Partial {
		args = append(args, "partial", true)
		if !round.list.Began.IsZero() {
			args = append(args, "query_started_at", round.list.Began)
		}
		if !round.list.At.IsZero() {
			args = append(args, "query_finished_at", round.list.At)
		}
	}
	slog.Info("card is in use outside the platform", args...)
}

func sameProcesses(a, b []proto.CardProcess) bool {
	return slices.EqualFunc(a, b, func(p, q proto.CardProcess) bool { return processKey(p) == processKey(q) })
}
