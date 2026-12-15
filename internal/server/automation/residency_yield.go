package automation

import (
	"errors"
	"slices"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/yieldpolicy"
)

type yieldMember struct {
	order YieldOrder
	// deadline is set while a wait-mode holder drains before the group
	// sleeps; zero for an abort holder or one that had nothing running.
	deadline time.Time
	params   map[string]any
	// policy, reason and drain terms are the qualification the batch was
	// assembled on. A delayed group revalidates them before it sleeps.
	policy     yieldpolicy.Policy
	reason     yieldpolicy.Reason
	drainAbort bool
	drainLimit time.Duration
}

type yieldBatch struct {
	members []yieldMember
	waiter  waiting
}

// yieldTogether lets in-flight requests finish as the holders' policies
// allow. It does not put one holder to sleep while others are still draining.
func (e *Evaluator) yieldTogether(now time.Time, holders []Holder, reasons []yieldpolicy.Reason, w waiting) {
	r := e.res
	batch := &yieldBatch{members: make([]yieldMember, len(holders)), waiter: w}
	draining := false
	for i, h := range holders {
		member := &batch.members[i]
		member.order = YieldOrder{DeploymentID: h.DeploymentID, Instances: append([]string(nil), h.Instances...)}
		member.params = map[string]any{"trigger": TriggerPreempt, "reason": string(reasons[i]), "for_deployment": w.id, "instances": h.Instances}
		member.policy = h.Policy
		member.reason = reasons[i]
		member.drainAbort, member.drainLimit = h.Policy.Drain()
		if reasons[i] == yieldpolicy.ReasonIdle {
			continue
		}
		member.order.Abort = member.drainAbort
		if !member.drainAbort && r.source.InstancesInFlight(h.Instances) > 0 {
			member.deadline = now.Add(member.drainLimit)
			r.actions.Drain(h.DeploymentID, h.Instances, true)
			r.dueAt(now.Add(min(member.drainLimit, busyPoll)))
			draining = true
		}
	}
	if !draining {
		e.sleepYieldBatch(batch)
		return
	}
	for _, member := range batch.members {
		r.draining[member.order.DeploymentID] = batch
	}
}

// finishDrains waits for the last holder in each batch. At that point the
// product action can read current policies and admit and write all sleeps.
// waiters is the evaluation's waiter snapshot: a batch whose waiter is gone
// or changed is released before its holders' deadlines are waited on, and
// the same snapshot is reused to revalidate what is about to be ordered.
// A resume is not in Waiters; its own terms are checked when the batch is
// ready to act.
func (e *Evaluator) finishDrains(now time.Time, waiters []Waiter, waitersOK bool) {
	r := e.res
	for id, batch := range r.draining {
		if id != batch.members[0].order.DeploymentID {
			continue
		}
		if waitersOK {
			obsolete := !batch.waiter.resume && !batchWaiterStillWaits(batch.waiter, waiters)
			if batch.waiter.resume {
				_, obsolete = r.source.Wakeable(batch.waiter.id)
				obsolete = !obsolete
			}
			if obsolete {
				r.releaseDrains(batch)
				continue
			}
		}
		if !waitersOK {
			// The waiter list could not be read: read state is unknown, so
			// keep the batch's due time in view without releasing or acting
			// on it.
			for i := range batch.members {
				member := &batch.members[i]
				if !member.deadline.IsZero() && now.Before(member.deadline) {
					r.dueAt(member.deadline)
					r.dueAt(now.Add(busyPoll))
				}
			}
			continue
		}
		// A deadline that has run out on a holder still serving is not a
		// reason to wait further: the group acts on it now and the order
		// cuts that holder off. Only a deadline still in the future holds
		// the group back and asks for an earlier look.
		ready := true
		var newDrains []int
		for i := range batch.members {
			member := &batch.members[i]
			if member.reason == yieldpolicy.ReasonIdle {
				continue
			}
			busy := r.source.InstancesInFlight(member.order.Instances) > 0
			if member.deadline.IsZero() && !member.drainAbort && busy {
				// A wait-mode holder that was idle when the batch formed has
				// no deadline yet. If it is serving now, start its drain
				// under the same deadline rather than sleeping it with no
				// cutoff.
				newDrains = append(newDrains, i)
				ready = false
				continue
			}
			if busy && now.Before(member.deadline) {
				r.dueAt(member.deadline)
				r.dueAt(now.Add(busyPoll))
				ready = false
			}
			member.order.Abort = busy || (member.deadline.IsZero() && member.drainAbort)
		}
		if len(newDrains) > 0 {
			// Start the late drains only while the batch still qualifies:
			// a stale batch gives up its holds instead of draining for a
			// waiter or policy that no longer applies.
			if !e.drainsStillValid(now, batch, waiters) {
				r.releaseDrains(batch)
				continue
			}
			for _, i := range newDrains {
				member := &batch.members[i]
				member.deadline = now.Add(member.drainLimit)
				r.actions.Drain(member.order.DeploymentID, member.order.Instances, true)
				r.dueAt(now.Add(min(member.drainLimit, busyPoll)))
			}
			continue
		}
		if ready {
			if !e.drainsStillValid(now, batch, waiters) {
				r.releaseDrains(batch)
				continue
			}
			e.sleepYieldBatch(batch)
			r.releaseDrains(batch)
		}
	}
}

// batchWaiterStillWaits says the waiter a batch was formed for is still in
// the look's snapshot with the same policy and kind. A resume is not listed
// by Waiters; its own terms are checked when the batch is ready to act.
func batchWaiterStillWaits(w waiting, waiters []Waiter) bool {
	for _, cur := range waiters {
		if cur.DeploymentID == w.id {
			return cur.Place == w.place && cur.Policy == w.policy
		}
	}
	return false
}

// drainsStillValid rechecks what the batch was assembled on before its
// delayed sleep acts: the waiter still waits on the same terms, the same
// holders still block it, and each holder still qualifies under its current
// policy and activity. If any of it changed, the group gives up its holds and
// is planned again from the current state rather than sleeping on stale terms.
func (e *Evaluator) drainsStillValid(now time.Time, batch *yieldBatch, waiters []Waiter) bool {
	r := e.res
	w := batch.waiter
	waiterPolicy, ok := e.currentWaiterPolicy(w, waiters)
	if !ok || waiterPolicy != w.policy {
		return false
	}
	if w.resume && e.cardsHeld(w.id) {
		return false
	}
	blocking, err := r.source.Blocking(w.id)
	if err != nil || blocking.Blocked || len(blocking.Holders) != len(batch.members) {
		return false
	}
	for i := range batch.members {
		member := &batch.members[i]
		holder := blocking.Holders[i]
		if holder.DeploymentID != member.order.DeploymentID || !slices.Equal(holder.Instances, member.order.Instances) {
			return false
		}
		if holder.Starting || holder.Waking || holder.Policy != member.policy {
			return false
		}
		abort, limit := holder.Policy.Drain()
		if abort != member.drainAbort || limit != member.drainLimit {
			return false
		}
		// holderState records the start of a holder's serving turn, which
		// must not happen until the group is confirmed. Read the state with
		// the same rules without mutating the arbiter's turn bookkeeping.
		state := e.holderStateRead(now, holder)
		reason, yields := yieldpolicy.Yields(state, yieldpolicy.Waiter{Policy: waiterPolicy})
		if !yields || reason != member.reason {
			return false
		}
	}
	return true
}

// holderStateRead is holderState without its effect on turn or starting
// bookkeeping, for checking whether a delayed batch still qualifies.
func (e *Evaluator) holderStateRead(now time.Time, h Holder) yieldpolicy.Holder {
	r := e.res
	since := e.started
	if at, ok := r.awakeAt[h.DeploymentID]; ok && at.After(since) {
		since = at
	}
	// turnStart caches its answer; use the same cached start without writing
	// a new entry for a holder the delayed group may no longer act on.
	start := since
	turn := h.Policy.Turn()
	if turn > 0 && len(h.Instances) > 0 {
		key := strings.Join(slices.Sorted(slices.Values(h.Instances)), ",")
		if seen, ok := r.awakeSeen[h.DeploymentID]; ok && seen.instances == key && now.Sub(seen.read) < awakeRecheck {
			if seen.ok && !seen.at.After(now) {
				start = seen.at
			}
		} else if at, found := r.source.AwakeSince(h.DeploymentID, h.Instances, turn); found && !at.After(now) {
			start = at
		}
		if at, ok := r.awakeAt[h.DeploymentID]; ok && at.After(start) {
			start = at
		}
	}
	out := yieldpolicy.Holder{Policy: h.Policy, AwakeFor: now.Sub(start)}
	act := r.source.Activity(h.DeploymentID)
	out.Busy = act.InFlight > 0 || act.Held > 0
	if !out.Busy {
		last := since
		if act.LastRequest.After(last) {
			last = act.LastRequest
		}
		out.IdleFor = now.Sub(last)
	}
	return out
}

// currentWaiterPolicy reads the waiter as it is now: still listed with its
// requests, or still a wakeable sleeper for a resume.
func (e *Evaluator) currentWaiterPolicy(w waiting, waiters []Waiter) (yieldpolicy.Policy, bool) {
	r := e.res
	if w.resume {
		return r.source.Wakeable(w.id)
	}
	for _, cur := range waiters {
		if cur.DeploymentID == w.id {
			if cur.Place != w.place {
				return yieldpolicy.Policy{}, false
			}
			return cur.Policy, true
		}
	}
	return yieldpolicy.Policy{}, false
}

func (r *residencyState) releaseDrains(batch *yieldBatch) {
	for _, member := range batch.members {
		id := member.order.DeploymentID
		delete(r.draining, id)
		if !member.deadline.IsZero() {
			r.actions.Drain(id, member.order.Instances, false)
		}
	}
}

// endTerm removes the routing holds that belong to this leadership term.
func (e *Evaluator) endTerm() {
	if e.res != nil {
		for id, batch := range e.res.draining {
			if id != batch.members[0].order.DeploymentID {
				continue
			}
			e.res.releaseDrains(batch)
		}
	}
}

func (e *Evaluator) sleepYieldBatch(batch *yieldBatch) {
	orders := make([]YieldOrder, len(batch.members))
	for i, member := range batch.members {
		orders[i] = member.order
		member.params["abort"] = member.order.Abort
	}
	levels, failed, err := e.res.actions.YieldGroup(orders)
	if err != nil {
		member := batch.members[failed]
		e.recordHolderSleep(member.order.DeploymentID, member.params, 0, err)
		return
	}
	for i, member := range batch.members {
		e.recordHolderSleep(member.order.DeploymentID, member.params, levels[i], nil)
	}
}

func (e *Evaluator) sleepHolder(id uint, instances []string, abort bool, params map[string]any) {
	params["abort"] = abort
	level, err := e.res.actions.Yield(id, instances, abort)
	e.recordHolderSleep(id, params, level, err)
}

func (e *Evaluator) recordHolderSleep(id uint, params map[string]any, level int, err error) {
	r := e.res
	if errors.Is(err, ErrWakeLanding) {
		// Its wake was ordered since the look. Judge it again once it serves.
		r.dueAt(e.now().Add(startingPoll))
		return
	}
	if err != nil {
		failed := copyParams(params)
		failed["action"] = "sleep"
		failed["reason"] = err.Error()
		if code, ok := codeOf(err); ok {
			failed["reason_code"] = code
		}
		e.actions.Record(id, EventScheduleActionFailed, failed)
		return
	}
	params["level"] = level
	e.actions.Record(id, EventAutoSleep, params)
	delete(r.awakeAt, id)
	delete(r.awakeSeen, id)
	if to, ok := params["for_deployment"].(uint); ok {
		r.yieldedFor[id] = yielded{to: to, at: e.now()}
	}
	if policy, ok := r.source.Wakeable(id); ok && policy.Preemptible() {
		r.preempted[id] = e.now()
	}
}
