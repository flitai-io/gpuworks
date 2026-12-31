package app

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/agent/engine"
	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Who else is using this node's cards.
//
// A training job started outside the platform can hold GPU memory beyond
// what the scheduler has reserved for its own instances.
//
// On partition-only cards, ADR 0068 admits more partitions after deducting
// foreign GPU memory. Check container roots so all workers of one partition
// count as its own. A whole-card engine already claims the card and may run
// any number of workers.

// learnCards records which card each device index names in a probe that
// listed the cards.
func (o *cardOccupancy) learnCards(gpus []proto.GPUInfo) {
	byIndex := make(map[int]string, len(gpus))
	for _, card := range gpus {
		if card.Index < 0 {
			continue
		}
		if ident := accelerator.CardIdent(card.UUID, card.PCIeBDF); ident != "" {
			byIndex[card.Index] = ident
		}
	}
	o.mu.Lock()
	o.identOfIndex = byIndex
	o.mu.Unlock()
}

// identOf is the card a device index named in the last probe, if any.
func (o *cardOccupancy) identOf(index int) (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	ident, ok := o.identOfIndex[index]
	return ident, ok
}

// occupancyReleaseRounds is how many readings in a row must find a card free
// before it is let go: about three minutes.
const occupancyReleaseRounds = 3

// All container lookups in one status report share the budget of a single
// runtime inspection, even on nodes with many partitions.
const partitionOwnershipBudget = 10 * time.Second

// foreign reports whether the last answer found somebody outside the
// platform using the card.
func (o *cardOccupancy) foreign(ident string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.byCard[ident].foreign) > 0
}

// smokeOccupancyGrace is how long after a runtime check a listing may still
// show its process: npu-smi's table is reused for five seconds, and the
// listing is read a moment after the probe that fetched it.
const smokeOccupancyGrace = 15 * time.Second

// A nil readings slice means that the entire observation failed. A
// successful partial observation may still contain useful process rows.
type occupancyRound struct {
	asked, listed time.Time
	before        map[string]int
	beforeKnown   bool
	list          gpu.ProcessList
	readings      []cardReading
	skipCode      string
}

type cardReading struct {
	rows                         []proto.CardProcess
	slots                        int
	partition, sleeping, skipped bool
	sleepPIDs                    map[int]bool
	// nil means no current proof. An empty non-nil result proves none
	// of the listed PIDs belong to the partition.
	verified map[int]bool
}

// applyForeignProcesses reports the device charges first. Holders reported
// by the runtime are independent of whether the vendor query succeeded.
func (c *nodeCards) applyForeignProcesses(ctx context.Context, gpus []proto.GPUInfo, probeOK bool) map[string]string {
	defer c.applyExternalHolders(ctx, gpus)
	lister, ok := c.deps.prober().(gpu.ComputeProcessLister)
	if !ok || len(gpus) == 0 {
		return nil
	}
	if !probeOK {
		return c.occupancy.update(gpus, occupancyRound{skipCode: proto.CardCheckSkipProbeFailed})
	}
	round := c.collectOccupancy(ctx, gpus, lister)
	return c.occupancy.update(gpus, round)
}

// Keep all vendor calls and container lookups outside the state update.
func (c *nodeCards) collectOccupancy(ctx context.Context, gpus []proto.GPUInfo, lister gpu.ComputeProcessLister) occupancyRound {
	round := occupancyRound{asked: time.Now()}
	round.before, _, round.beforeKnown = c.cardsInUse()
	list, err := gpu.ReadComputeProcesses(ctx, lister)
	if err != nil {
		slog.Debug("compute processes unavailable; card occupancy restated", "err", err)
		round.skipCode = proto.CardCheckSkipUnavailable
		return round
	}
	ours, partitions, known := c.cardsInUse()
	if !known {
		// At startup we may not yet know the desired instances. Do not
		// call the workers of those instances foreign.
		round.skipCode = proto.CardCheckSkipDeferred
		return round
	}
	// A cached list can predate a teardown. Use the start of the query
	// that produced it, even if the answer arrived after the teardown.
	round.list = list
	round.listed = list.Began
	if round.listed.IsZero() {
		round.listed = list.At
	}
	if round.listed.IsZero() || round.listed.After(round.asked) {
		round.listed = round.asked
	}
	if list.Partial {
		round.skipCode = proto.CardCheckSkipUnavailable
	}
	lookupCtx, cancel := context.WithTimeout(ctx, partitionOwnershipBudget)
	defer cancel()
	sleeping := c.sleepingCardPIDs()
	eng := c.deps.engine()
	round.readings = make([]cardReading, len(gpus))
	for i, card := range gpus {
		if !accelerator.CardUsable(card.Ownership) {
			continue
		}
		id := accelerator.CardIdent(card.UUID, card.PCIeBDF)
		r := &round.readings[i]
		// A smoke test's own worker can appear in the vendor list.
		if c.smoke.Load().runnerOrNil().Touched(id, smokeOccupancyGrace+round.asked.Sub(round.listed)) {
			r.skipped = true
			continue
		}
		r.rows = cardProcesses(card, list.Processes)
		r.slots, r.partition = ours[id], partitions[id]
		r.sleepPIDs, r.sleeping = sleeping[id]
		// Even a partial snapshot can prove ancestry for the PIDs it
		// contains. Today's roots cannot verify an old snapshot.
		if r.partition && r.slots > 0 && !r.sleeping && !round.listed.Before(round.asked) {
			r.verified = verifyPartitionPIDs(lookupCtx, eng, card, *r, c.occupancy.foreign(id))
		}
	}
	return round
}

// The usual one-worker partition needs no runtime lookup. Recheck a previous
// foreign report too, so one persisted before an upgrade can age out.
func verifyPartitionPIDs(ctx context.Context, eng *engine.Engine, card proto.GPUInfo, r cardReading, previouslyHeld bool) map[int]bool {
	if eng == nil || ctx.Err() != nil || len(r.rows) == 0 || (len(r.rows) <= r.slots && !previouslyHeld) {
		return nil
	}
	var pids []int
	for _, p := range r.rows {
		if p.PID > 0 {
			pids = append(pids, p.PID)
		}
	}
	if len(pids) == 0 {
		return nil
	}
	return eng.PartitionProcessPIDs(ctx, card, r.slots, pids)
}

// sleepingCardPIDs are the cards of ours on which every instance sleeps and
// its engine's process is known (engine.SleepingCardPIDs), with those
// processes. sleepingCards is the seam tests use.
func (c *nodeCards) sleepingCardPIDs() map[string]map[int]bool {
	if c.sleepingCards != nil {
		return c.sleepingCards()
	}
	eng := c.deps.engine()
	if eng == nil {
		return nil
	}
	return eng.SleepingCardPIDs()
}

// cardsInUse are the hardware identities this agent's own instances
// occupy, and whether that is known at all. It is the one answer to "is
// this card ours already", asked both by the runtime check (which leaves
// such a card alone) and by the occupancy report (which does not call its
// processes foreign).
//
// Identities, not device indexes: an index is placement-time and drifts,
// and comparing a drifted one called the wrong cards ours.
//
// known is false until the control plane has told this agent what to run.
// An agent that has just restarted still has its instances running on the
// cards, so an empty set read as "none of these are ours" would call every
// one of them foreign — measured on gpu3, where both cards were reported
// as used outside the platform for one report after an agent upgrade.
//
// An instance whose desired state binds no identity is named by its device
// indexes through the last probe. Leaving it out is the same mistake: a
// server that launched instances before cards were bound replayed them
// without identities, and every card serving one of them was reported as
// held outside the platform and stopped being scheduled. Until a probe has
// named those indexes, the answer is not known.
//
// heldCards is a seam: the engine starts containers, which a test of
// these rules has no business doing.
//
// Each card counts how many of our instances hold it: an instance waiting on
// its old generation counts for both.
//
// partitionsOnly are the cards of ours that hold only memory-limited
// partitions (engine.HeldCards.Partitions).
func (c *nodeCards) cardsInUse() (cards map[string]int, partitionsOnly map[string]bool, known bool) {
	var held engine.HeldCards
	eng := c.deps.engine()
	switch {
	case c.heldCards != nil:
		held, known = c.heldCards(), true
	case eng == nil:
		return map[string]int{}, map[string]bool{}, false
	default:
		held, known = eng.HeldCards(), eng.DesiredKnown()
	}
	count := func(idents []string, indexes []int) map[string]int {
		out := map[string]int{}
		for _, ident := range idents {
			if ident != "" {
				out[ident]++
			}
		}
		for _, index := range indexes {
			ident, ok := c.occupancy.identOf(index)
			if !ok {
				known = false
				continue
			}
			out[ident]++
		}
		return out
	}
	idents, indexes := c.occupancy.heldByComputeContainers()
	ours := count(slices.Concat(held.Idents, idents), slices.Concat(held.Indexes, indexes))
	partitions := count(held.Partitions, held.PartitionIndexes)
	partitionsOnly = map[string]bool{}
	for ident, slots := range ours {
		if partitions[ident] == slots {
			partitionsOnly[ident] = true
		}
	}
	return ours, partitionsOnly, known
}
