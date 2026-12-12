package proxy

import (
	"math"
	"time"

	"gpuworks.ai/gpuworks/internal/server/routingrules"
)

// The routing rules (routingrules) as the gateway applies them. Each replica's
// part of it is in its instanceState, beside its leases:
//
//   - Slow start: a replica that enters the route table after this process
//     saw it absent (it became ready, restarted, woke) is ramped up from the
//     rule's initial concurrency to its capacity over the window. One that was
//     serving when the process started (a server restart, a new cluster
//     leader) counts as warm: nothing here says how long it has served.
//   - Slow replica: each replica's mean time to first token over the last
//     minute (streamed replies only; another reply has no first token) is
//     compared with its siblings' median when the route table is rebuilt (at
//     least every routeRefreshInterval). One at the threshold or over keeps
//     the rule's share; it gets its full share again once it has stayed under
//     the threshold for routingrules.SlowReplicaRecovery, or has had too few
//     requests to compare for that long.
//
// Neither refuses a request: a replica over its slow start ramp, or slow, is
// passed over only while another can take the request.

// ttftHalf is one of the two buckets a replica's first-token times fall in:
// the mean is over the last one to two buckets.
const ttftHalf = routingrules.SlowReplicaRecovery / 2

type ttftBucket struct {
	sumMs float64
	n     int
}

// ttftWindow keeps a replica's first-token times of the last minute, in two
// half-minute buckets.
type ttftWindow struct {
	start     time.Time
	cur, prev ttftBucket
}

func (w *ttftWindow) roll(now time.Time) {
	if w.start.IsZero() {
		w.start = now
		return
	}
	if now.Sub(w.start) >= 2*ttftHalf {
		*w = ttftWindow{start: now}
		return
	}
	if now.Sub(w.start) >= ttftHalf {
		w.prev, w.cur = w.cur, ttftBucket{}
		w.start = w.start.Add(ttftHalf)
	}
}

func (w *ttftWindow) add(ms float64, now time.Time) {
	w.roll(now)
	w.cur.sumMs += ms
	w.cur.n++
}

// mean is the mean of the window's times and how many there are.
func (w *ttftWindow) mean(now time.Time) (float64, int) {
	w.roll(now)
	n := w.cur.n + w.prev.n
	if n == 0 {
		return 0, 0
	}
	return (w.cur.sumMs + w.prev.sumMs) / float64(n), n
}

// observeTTFT records a streamed reply's time to first token on the replica
// that gave it.
func (b *balancer) observeTTFT(instanceUUID string, ttft time.Duration) {
	if instanceUUID == "" || ttft <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.state(instanceUUID).ttft.add(float64(ttft)/float64(time.Millisecond), b.clock())
}

func (b *balancer) clock() time.Time {
	if b.now == nil {
		return time.Now()
	}
	return b.now()
}

// routeGroup is one deployment's candidates in a route table, with the
// routing rules in force for it (nil when none apply).
type routeGroup struct {
	rules      *routingrules.Effective
	candidates []candidate
}

// routingEvent is a routing change of a replica to write to its timeline.
type routingEvent struct {
	instanceUUID string
	code         string
	params       map[string]any
}

// observe takes the replicas a route table rebuild found serving, by
// deployment: it starts the slow start of each that entered since the last
// one, assesses slow replicas, and forgets the state of the replicas that
// left with nothing in flight (gc). It returns the routing changes to record.
func (b *balancer) observe(groups []routeGroup) []routingEvent {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock()
	var events []routingEvent
	seen := make(map[string]bool)
	for _, g := range groups {
		for _, c := range g.candidates {
			seen[c.instanceUUID] = true
			s := b.state(c.instanceUUID)
			if s.serving {
				continue
			}
			s.serving = true
			if !b.primed {
				continue
			}
			s.servingSince = now
			if g.rules != nil && g.rules.SlowStart.Enabled {
				events = append(events, routingEvent{c.instanceUUID, routingrules.EventSlowStartBegan, map[string]any{
					"window_seconds": g.rules.SlowStart.WindowSeconds, "initial_concurrency": g.rules.SlowStart.InitialConcurrency}})
			}
		}
		events = b.assessSlow(g, now, events)
	}
	for uuid, s := range b.states {
		if seen[uuid] {
			continue
		}
		if s.inflight.total == 0 {
			delete(b.states, uuid)
			continue
		}
		s.serving, s.servingSince, s.slow, s.fastSince = false, time.Time{}, false, time.Time{}
	}
	b.primed = true
	return events
}

// assessSlow judges g's replicas against its slow replica rule. The caller
// holds b.mu.
func (b *balancer) assessSlow(g routeGroup, now time.Time, events []routingEvent) []routingEvent {
	rule := routingrules.SlowReplica{}
	if g.rules != nil {
		rule = g.rules.SlowReplica
	}
	recovered := func(uuid string, s *instanceState, reason string) {
		s.slow, s.fastSince = false, time.Time{}
		events = append(events, routingEvent{uuid, routingrules.EventSlowReplicaRecovered, map[string]any{"reason": reason}})
	}
	if !rule.Enabled {
		for _, c := range g.candidates {
			if s := b.state(c.instanceUUID); s.slow {
				recovered(c.instanceUUID, s, "rule_off")
			}
		}
		return events
	}
	samples := make([]routingrules.TTFTSample, len(g.candidates))
	for i, c := range g.candidates {
		mean, n := b.state(c.instanceUUID).ttft.mean(now)
		samples[i] = routingrules.TTFTSample{MeanMs: mean, N: n}
	}
	for i, cmp := range routingrules.Compare(samples) {
		c := g.candidates[i]
		s := b.state(c.instanceUUID)
		if !cmp.Compared {
			// Too few requests to compare. A slow replica keeps a small
			// share and may stay under the count; it gets its full share
			// back after the recovery time to be measured again.
			if s.slow {
				if s.fastSince.IsZero() {
					s.fastSince = now
				} else if now.Sub(s.fastSince) >= routingrules.SlowReplicaRecovery {
					recovered(c.instanceUUID, s, "no_samples")
				}
			}
			continue
		}
		s.ttftRatio = cmp.Ratio
		slow := rule.IsSlow(samples[i].MeanMs, cmp.Median)
		switch {
		case slow && !s.slow:
			s.slow, s.fastSince = true, time.Time{}
			_, keep := rule.Resolved()
			events = append(events, routingEvent{c.instanceUUID, routingrules.EventSlowReplicaDetected, map[string]any{
				"ttft_ms": math.Round(samples[i].MeanMs), "median_ms": math.Round(cmp.Median), "ratio": math.Round(cmp.Ratio*10) / 10, "keep_percent": keep}})
		case slow:
			s.fastSince = time.Time{}
		case s.slow && s.fastSince.IsZero():
			s.fastSince = now
		case s.slow && now.Sub(s.fastSince) >= routingrules.SlowReplicaRecovery:
			recovered(c.instanceUUID, s, "recovered")
		}
	}
	return events
}

// rampTarget is what a warming replica ramps up to: its run slots under its
// administrator's limit, or the capacity its siblings imply when its launch
// states none; when no replica states any, the most any sibling has in
// flight, so it ramps toward what its siblings carry.
func rampTarget(c candidate, capacity capacities, busiest int) int {
	target := c.slots
	if target <= 0 && capacity.known {
		target = int(capacity.fallback)
	}
	if target <= 0 {
		target = busiest
	}
	if c.routeLimit > 0 && (target <= 0 || c.routeLimit < target) {
		target = c.routeLimit
	}
	return target
}

// softCap is how many requests c may take before its siblings are preferred
// (0 for no cap): its administrator's limit, lowered by its slow start ramp
// while that limits it. warming says c is within its slow start window,
// whether or not the ramp limits it now (it does not while its target is no
// more than the start, as when no replica states run slots and its siblings
// are idle). The caller holds b.mu.
func (b *balancer) softCap(c candidate, s *instanceState, capacity capacities, busiest int, now time.Time) (cap int, warming bool) {
	cap = c.routeLimit
	if c.rules == nil || !c.rules.SlowStart.Enabled || s.servingSince.IsZero() {
		return cap, false
	}
	elapsed := now.Sub(s.servingSince)
	if c.rules.SlowStart.Remaining(elapsed) <= 0 {
		return cap, false
	}
	if ramp, limiting := c.rules.SlowStart.RampCap(elapsed, rampTarget(c, capacity, busiest)); limiting && (cap == 0 || ramp < cap) {
		cap = ramp
	}
	return cap, true
}

// keepFraction is the share of its requests c keeps: the slow replica
// rule's when it is slow, else all of them. The caller holds b.mu.
func keepFraction(c candidate, s *instanceState) float64 {
	if !s.slow || c.rules == nil || !c.rules.SlowReplica.Enabled {
		return 1
	}
	return c.rules.SlowReplica.KeepFraction()
}

// views is the gateway's word on each of candidates (routingrules.ReplicaView),
// in their order. A replica the balancer holds no state for is idle.
func (b *balancer) views(candidates []candidate) []routingrules.ReplicaView {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock()
	capacity := replicaCapacity(candidates)
	busiest := b.busiest(candidates)
	out := make([]routingrules.ReplicaView, 0, len(candidates))
	for _, c := range candidates {
		s, ok := b.states[c.instanceUUID]
		if !ok {
			s = &instanceState{}
		}
		v := routingrules.ReplicaView{InstanceUUID: c.instanceUUID, Inflight: s.inflight.total, RunSlots: c.slots, Paused: c.routePaused, Limit: c.routeLimit,
			Load: math.Round(s.cost/capacity.of(c)*100) / 100}
		cap, warming := b.softCap(c, s, capacity, busiest, now)
		v.Cap = cap
		if warming {
			v.SlowStartRemainingSeconds = int(math.Ceil(c.rules.SlowStart.Remaining(now.Sub(s.servingSince)).Seconds()))
		}
		mean, n := s.ttft.mean(now)
		v.TTFTMs, v.TTFTSamples = math.Round(mean), n
		v.TTFTRatio = math.Round(s.ttftRatio*10) / 10
		slow := keepFraction(c, s) < 1
		if slow {
			_, v.KeepPercent = c.rules.SlowReplica.Resolved()
		}
		switch {
		case c.routePaused:
			v.State = routingrules.StatePaused
		case now.Before(s.cooldownUntil):
			v.State = routingrules.StateCooling
		case warming:
			v.State = routingrules.StateSlowStart
		case slow:
			v.State = routingrules.StateSlow
		case c.routeLimit > 0:
			v.State = routingrules.StateLimited
		default:
			v.State = routingrules.StateServing
		}
		out = append(out, v)
	}
	return out
}

// RoutingReplicas is the gateway's word on each replica of a deployment it
// routes to (routingrules.ReplicaView), paused ones included; ok is false
// when the route table does not route the deployment's replicas itself
// (not running, multi-node, or no table yet).
func (p *Proxy) RoutingReplicas(deploymentID uint) ([]routingrules.ReplicaView, bool) {
	rd := p.routes.deployment(deploymentID)
	if rd == nil || rd.nnodes > 1 {
		return nil, false
	}
	return p.balancer.views(rd.candidates), true
}

// activeInstances is the instances the snapshot routes to.
func (s *routeSnapshot) activeInstances() map[string]bool {
	active := make(map[string]bool)
	for _, rd := range s.byID {
		for _, c := range rd.candidates {
			active[c.instanceUUID] = true
		}
	}
	return active
}

// groups is the snapshot's candidates by deployment, with each one's
// routing rules (routing_state.go).
func (s *routeSnapshot) groups() []routeGroup {
	out := make([]routeGroup, 0, len(s.byID))
	for _, rd := range s.byID {
		out = append(out, routeGroup{rules: rd.rules, candidates: rd.candidates})
	}
	return out
}
