package automation

import (
	"errors"
	"time"

	"gpuworks.ai/gpuworks/internal/server/yieldpolicy"
)

type yieldMember struct {
	order YieldOrder
	// deadline is set for a holder whose in-flight requests may run on
	// while the group prepares to sleep. Only these holders are drained.
	deadline time.Time
	params   map[string]any
}

type yieldBatch struct {
	members []yieldMember
}

// yieldTogether lets in-flight requests finish as the holders' policies
// allow. It does not put one holder to sleep while others are still draining.
func (e *Evaluator) yieldTogether(now time.Time, holders []Holder, reasons []yieldpolicy.Reason, w waiting) {
	r := e.res
	batch := &yieldBatch{members: make([]yieldMember, len(holders))}
	draining := false
	for i, h := range holders {
		member := &batch.members[i]
		member.order = YieldOrder{DeploymentID: h.DeploymentID, Instances: h.Instances}
		member.params = map[string]any{"trigger": TriggerPreempt, "reason": string(reasons[i]), "for_deployment": w.id, "instances": h.Instances}
		if reasons[i] == yieldpolicy.ReasonIdle {
			continue
		}
		abort, limit := h.Policy.Drain()
		member.order.Abort = abort
		if !abort && r.source.InstancesInFlight(h.Instances) > 0 {
			member.deadline = now.Add(limit)
			r.actions.Drain(h.DeploymentID, h.Instances, true)
			r.dueAt(now.Add(min(limit, busyPoll)))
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
func (e *Evaluator) finishDrains(now time.Time) {
	r := e.res
	for id, batch := range r.draining {
		if id != batch.members[0].order.DeploymentID {
			continue
		}
		ready := true
		for i := range batch.members {
			member := &batch.members[i]
			if member.deadline.IsZero() {
				continue
			}
			busy := r.source.InstancesInFlight(member.order.Instances) > 0
			if busy && now.Before(member.deadline) {
				r.dueAt(member.deadline)
				r.dueAt(now.Add(busyPoll))
				ready = false
			}
			member.order.Abort = busy
		}
		if ready {
			e.sleepYieldBatch(batch)
			r.releaseDrains(batch)
		}
	}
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
		for _, batch := range e.res.draining {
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
