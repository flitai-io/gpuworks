package controller

import (
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// DrainProbe reports how much work an instance still holds at the gateway:
// requests it answers and, for a prefill instance, KV it keeps for a decoder
// that has not pulled it yet. The app wires the gateway in
// (SetInstanceViews); without one, draining waits only for the minimum below.
type DrainProbe interface {
	InFlight(instanceUUID string) int
}

// Draining bounds. The gateway stops routing new work to a draining instance
// as soon as its route table rebuilds; drainMin covers that rebuild. drainMax
// bounds the wait for a request that never finishes when no explicit
// DrainDeadline is persisted on the instance row.
const (
	drainMin  = 3 * time.Second
	drainMax  = 5 * time.Minute
	drainPoll = 2 * time.Second
	// DefaultTermDrainIdleWindow is how long a new leadership term of a
	// cluster member waits from its start (Controller.watchingSince) before
	// treating zero gateway in-flight work as idle for draining instances:
	// streams started on the previous leader may still run on its retired
	// data lane (ADR 0096, ADR 0109 decision 2).
	DefaultTermDrainIdleWindow = 60 * time.Second
)

// WithTermDrainIdleWindow wraps probe so a draining instance is not treated
// as idle until window has elapsed since the controller's leadership term
// began. A nil probe or non-positive window returns probe unchanged.
func WithTermDrainIdleWindow(probe DrainProbe, window time.Duration) DrainProbe {
	if probe == nil || window <= 0 {
		return probe
	}
	return termDrainProbe{DrainProbe: probe, window: window}
}

type termDrainProbe struct {
	DrainProbe
	window time.Duration
}

func (p termDrainProbe) termDrainIdleWindow() time.Duration { return p.window }

func (c *Controller) inTermDrainIdleWindow(now time.Time) bool {
	if c.watchingSince.IsZero() {
		return false
	}
	tp, ok := c.views.drain.(interface{ termDrainIdleWindow() time.Duration })
	if !ok {
		return false
	}
	window := tp.termDrainIdleWindow()
	return window > 0 && now.Sub(c.watchingSince) < window
}

// drainedOutcome describes an instance whose drain has ended: either cleanly
// once in-flight work reached zero, or by hitting its drain deadline (ADR 0159).
type drainedOutcome struct {
	inst            store.Instance
	timedOut        bool
	duration        time.Duration
	inFlight        int
	inFlightUnknown bool
}

// drainedUnits returns the draining instances that may be removed now.
func (c *Controller) drainedUnits(depID uint, draining []store.Instance) []store.Instance {
	outcomes := c.drainedUnitOutcomes(depID, draining)
	out := make([]store.Instance, len(outcomes))
	for i := range outcomes {
		out[i] = outcomes[i].inst
	}
	return out
}

// drainedUnitOutcomes evaluates draining instances against their persisted
// DrainStartedAt/DrainDeadline (falling back to in-memory drainClocks and
// drainMax for legacy rows without persisted timestamps) and schedules the
// next reconcile poll if any remain waiting.
//
// Rules (ADR 0159):
//   - drainMin (3s) always applies so the gateway route table drops the
//     instance before its container is stopped, even for a 0s deadline.
//   - Before the deadline, the HA leader-term idle window conservatively treats
//     the instance as busy; once the deadline passes, the hard cutoff wins and
//     records inFlightUnknown when the idle window is still active.
func (c *Controller) drainedUnitOutcomes(depID uint, draining []store.Instance) []drainedOutcome {
	now := c.now()
	unseen := c.inTermDrainIdleWindow(now)
	inFlight := func(uuid string) int {
		if c.views.drain == nil {
			return 0
		}
		return c.views.drain.InFlight(uuid)
	}
	done, waiting, nextWake := c.drainClocks.advanceInstances(depID, draining, now, unseen, inFlight)
	var ready []drainedOutcome
	for i := range draining {
		if outcome, ok := done[draining[i].UUID]; ok {
			outcome.inst = draining[i]
			ready = append(ready, outcome)
		}
	}
	if waiting {
		poll := drainPoll
		if nextWake > 0 && nextWake < poll {
			poll = nextWake
		}
		c.q.addAfter(depKey(depID), poll)
	}
	return ready
}

// drainClocks is when each draining instance without a persisted DrainStartedAt
// was first seen draining, by deployment. Its zero value is ready to use.
type drainClocks struct {
	mu    sync.Mutex
	byDep map[uint]map[string]time.Time // by deployment, then instance
}

// advance moves dep's clocks to now for the instances still draining and
// says which may be removed (drained for drainMax, or for drainMin while not
// busy) and whether any is still waiting. Kept for unit tests exercising the
// in-memory fallback clock directly.
func (d *drainClocks) advance(dep uint, draining []string, now time.Time, busy func(string) bool) (ready map[string]bool, waiting bool) {
	insts := make([]store.Instance, len(draining))
	for i, uuid := range draining {
		insts[i] = store.Instance{UUID: uuid}
	}
	inFlight := func(uuid string) int {
		if busy != nil && busy(uuid) {
			return 1
		}
		return 0
	}
	outcomes, w, _ := d.advanceInstances(dep, insts, now, false, inFlight)
	ready = make(map[string]bool, len(outcomes))
	for uuid := range outcomes {
		ready[uuid] = true
	}
	return ready, w
}

func (d *drainClocks) advanceInstances(dep uint, draining []store.Instance, now time.Time, unseen bool, inFlight func(string) int) (ready map[string]drainedOutcome, waiting bool, nextWake time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	clocks := d.byDep[dep]
	next := map[string]time.Time{}
	ready = map[string]drainedOutcome{}
	noteWake := func(rem time.Duration) {
		if rem <= 0 {
			return
		}
		if nextWake == 0 || rem < nextWake {
			nextWake = rem
		}
	}
	for _, inst := range draining {
		uuid := inst.UUID
		if _, already := ready[uuid]; already {
			continue
		}
		var since, deadline time.Time
		keepClock := false
		if override, hasClock := clocks[uuid]; hasClock {
			since = override
			keepClock = true
			if inst.DrainDeadline != nil {
				if inst.DrainStartedAt != nil {
					deadline = inst.DrainDeadline.Add(override.Sub(*inst.DrainStartedAt))
				} else {
					deadline = *inst.DrainDeadline
				}
			} else {
				deadline = since.Add(drainMax)
			}
		} else if inst.DrainStartedAt != nil {
			since = *inst.DrainStartedAt
			deadline = since.Add(drainMax)
			if inst.DrainDeadline != nil {
				deadline = *inst.DrainDeadline
			}
		} else {
			next[uuid] = now
			waiting = true
			noteWake(drainMin)
			continue
		}
		elapsed := now.Sub(since)
		if elapsed < 0 {
			elapsed = 0
		}
		if elapsed < drainMin {
			if keepClock {
				next[uuid] = since
			}
			waiting = true
			noteWake(drainMin - elapsed)
			continue
		}
		flight := 0
		if inFlight != nil {
			flight = inFlight(uuid)
		}
		if !now.Before(deadline) {
			timedOut := unseen || flight > 0
			ready[uuid] = drainedOutcome{
				inst:            inst,
				timedOut:        timedOut,
				duration:        elapsed,
				inFlight:        flight,
				inFlightUnknown: unseen && timedOut,
			}
			continue
		}
		if !unseen && flight == 0 {
			ready[uuid] = drainedOutcome{
				inst:     inst,
				timedOut: false,
				duration: elapsed,
			}
			continue
		}
		if keepClock {
			next[uuid] = since
		}
		waiting = true
		noteWake(deadline.Sub(now))
	}
	if len(next) == 0 {
		delete(d.byDep, dep)
		return ready, waiting, nextWake
	}
	if d.byDep == nil {
		d.byDep = map[uint]map[string]time.Time{}
	}
	d.byDep[dep] = next
	return ready, waiting, nextWake
}

// forget drops the clocks of dep's instances.
func (d *drainClocks) forget(dep uint) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.byDep, dep)
}

// retireDrained retires instances whose drain completed or timed out, recording
// the drain outcome event on each instance's timeline (ADR 0159).
func (c *Controller) retireDrained(dep *store.Deployment, insts []store.Instance, outcomes []drainedOutcome) error {
	if len(outcomes) == 0 {
		return nil
	}
	uuids := make([]string, 0, len(outcomes))
	for _, o := range outcomes {
		msg := "drained"
		code := store.EventInstanceDrainCompleted
		params := map[string]any{"duration_ms": o.duration.Milliseconds()}
		if o.timedOut {
			msg = "drain timed out"
			code = store.EventInstanceDrainTimedOut
			if o.inFlightUnknown {
				params["in_flight_unknown"] = true
			} else {
				params["in_flight"] = o.inFlight
			}
		}
		retired, err := c.store.RetireDrainedInstance(o.inst.UUID, msg, code, params)
		if err != nil {
			return err
		}
		if retired {
			uuids = append(uuids, o.inst.UUID)
		}
	}
	if len(uuids) == 0 {
		return nil
	}
	c.q.addAfter(depKey(dep.ID), c.retryBackoff)
	return c.pushRemoveOnline(insts, uuids)
}

// retire marks instances removing and asks their nodes to stop them;
// settleRetiring confirms them, keeping a row on an offline node until it
// reconnects. A failed push leaves the rows removing, and the next pass
// pushes again.
func (c *Controller) retire(dep *store.Deployment, insts []store.Instance, remove []store.Instance, message string) error {
	if len(remove) == 0 {
		return nil
	}
	uuids := make([]string, 0, len(remove))
	for _, inst := range remove {
		if err := c.store.SetInstanceState(inst.UUID, proto.InstRemoving, message); err != nil {
			return err
		}
		uuids = append(uuids, inst.UUID)
	}
	c.q.addAfter(depKey(dep.ID), c.retryBackoff)
	return c.pushRemoveOnline(insts, uuids)
}
