package proxy

import (
	"math/rand/v2"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/routingrules"
)

type candidate struct {
	instanceID   uint
	instanceUUID string
	nodeUUID     string
	port         int
	modelName    string
	uuidHash     uint64
	// kvHost and kvPort are a PD prefill instance's KV endpoint (its
	// bootstrap server on concurrent modes), read from its schedule record.
	kvHost string
	kvPort int
	// routedAt is one more than the routing generation (routingGeneration)
	// the route snapshot holding this candidate was built at, 0 for a
	// candidate read another way: while the generation has not moved, the
	// candidate's row is still what it was read as (instanceRowsUnchanged).
	routedAt uint64
	// slots is the replica's run slots, the concurrent-sequence cap its
	// launch states (deploy.RunSlots); 0 when it states none.
	slots int
	// prioritized: the replica was launched with the engine's priority
	// scheduling, so the gateway writes request priorities to it
	// (runsPriority) and its engine runs a higher class first.
	prioritized bool
	// routePaused and routeLimit are its administrator's routing control
	// (store.Instance.RoutePaused, RouteMaxInflight): paused takes no new
	// request (routable), a limit caps its concurrent requests.
	routePaused bool
	routeLimit  int
	// rules are its deployment's routing rules in force (routing_state.go),
	// shared by the deployment's candidates; nil when none apply.
	rules *routingrules.Effective
}

type instanceState struct {
	inflight inflightCounts
	// cost is the summed cost of the leases in inflight (routing_cost.go).
	cost          float64
	failStreak    int
	cooldownUntil time.Time
	// serving: the replica was in the last route table. servingSince is
	// when it entered after this process saw it absent (its slow start),
	// zero for one serving since the process started.
	serving      bool
	servingSince time.Time
	// ttft is its recent first-token times; slow says it keeps the slow
	// replica rule's share, ttftRatio its last comparison with its
	// siblings, and fastSince when a slow replica was first found under the
	// threshold again (or without enough requests to compare).
	ttft      ttftWindow
	slow      bool
	ttftRatio float64
	fastSince time.Time
}
type balancer struct {
	mu     sync.Mutex
	states map[string]*instanceState
	// primed: a route table was observed (observe); a replica entering a
	// later one starts its slow start.
	primed bool
	now    func() time.Time
	randN  func(int) int
	load   *engineLoad
}
type attemptOutcome int

const (
	outcomeOK attemptOutcome = iota
	outcomeUpstreamUnavailable
	outcomeConnFailure
	outcomeCanceled
)

type lease struct {
	c candidate
	// priority is the value the lease was counted under (admission), and
	// is given back under; cost likewise.
	priority  int
	cost      float64
	once      sync.Once
	releaseFn func(attemptOutcome)
}

func newBalancer(load *engineLoad) *balancer {
	return &balancer{states: make(map[string]*instanceState), now: time.Now, randN: rand.IntN, load: load}
}

func (b *balancer) state(uuid string) *instanceState {
	if b.states == nil {
		b.states = make(map[string]*instanceState)
	}
	s := b.states[uuid]
	if s == nil {
		s = &instanceState{}
		b.states[uuid] = s
	}
	return s
}

// inflight is the number of leases an instance currently holds.
func (b *balancer) inflight(uuid string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s, ok := b.states[uuid]; ok {
		return s.inflight.total
	}
	return 0
}

// pick leases the least loaded eligible candidate for adm: the one with the
// least cost in flight plus engine queue and KV penalty, over its capacity
// (routing_cost.go), a slow replica's capacity scaled by the share it keeps
// (routing_state.go). Candidates under their soft cap (an administrator's
// limit, a slow start ramp) are chosen from first. busy is true, and
// no lease is taken, when adm declares it would rather be refused and no
// eligible candidate has a free run slot for it (hasRoom); the candidates
// with one are then chosen from as from all.
func (b *balancer) pick(candidates []candidate, excluded map[string]bool, online func(string) bool, adm admission) (l *lease, busy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	nowFn := b.now
	if nowFn == nil {
		nowFn = time.Now
	}
	randFn := b.randN
	if randFn == nil {
		randFn = rand.IntN
	}
	now := nowFn()
	eligible := make([]candidate, 0, len(candidates))
	for _, c := range candidates {
		if !excluded[c.instanceUUID] && (online == nil || online(c.nodeUUID)) {
			eligible = append(eligible, c)
		}
	}
	if len(eligible) == 0 {
		return nil, false
	}
	if eligible = b.withRoom(eligible, adm); len(eligible) == 0 {
		return nil, true
	}
	pool := eligible[:0]
	for _, c := range eligible {
		if !now.Before(b.state(c.instanceUUID).cooldownUntil) {
			pool = append(pool, c)
		}
	}
	if len(pool) == 0 {
		pool = eligible
	}
	capacity := replicaCapacity(candidates)
	pool = b.underSoftCap(pool, capacity, now)
	best := make([]candidate, 0, len(pool))
	bestScore := 0.0
	for _, c := range pool {
		score := b.score(c, capacity, adm)
		if len(best) == 0 || score < bestScore {
			best = best[:0]
			best = append(best, c)
			bestScore = score
		} else if score == bestScore {
			best = append(best, c)
		}
	}
	c := best[0]
	if len(best) > 1 {
		c = best[randFn(len(best))]
	}
	return b.take(c, adm), false
}

// pickFailover leases the first eligible candidate in order that is not
// cooling down, under its soft cap and not slow; else the first not cooling
// down; else the first eligible one; for adm only among those with a free
// run slot, busy as for pick.
func (b *balancer) pickFailover(candidates []candidate, excluded map[string]bool, online func(string) bool, adm admission) (l *lease, busy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	nowFn := b.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	capacity := replicaCapacity(candidates)
	busiest := b.busiest(candidates)
	// fallback is the first eligible candidate, warm the first not cooling
	// down; preferred is taken at once.
	var fallback, warm *candidate
	for i := range candidates {
		c := &candidates[i]
		if excluded[c.instanceUUID] || (online != nil && !online(c.nodeUUID)) {
			continue
		}
		if !b.hasRoom(*c, adm) {
			busy = true
			continue
		}
		if fallback == nil {
			fallback = c
		}
		s := b.state(c.instanceUUID)
		if now.Before(s.cooldownUntil) {
			continue
		}
		if warm == nil {
			warm = c
		}
		if cap, _ := b.softCap(*c, s, capacity, busiest, now); (cap > 0 && s.inflight.total >= cap) || keepFraction(*c, s) < 1 {
			continue
		}
		return b.take(*c, adm), false
	}
	switch {
	case warm != nil:
		return b.take(*warm, adm), false
	case fallback != nil:
		return b.take(*fallback, adm), false
	}
	return nil, busy
}

// score is c's load once it takes adm, over its capacity, a slow replica's
// capacity scaled by the share it keeps; lower is preferred. Counting adm
// itself is what lets the capacity and the kept share decide between idle
// replicas: with nothing in flight every load would be 0, and 0 over any
// capacity ties. The caller holds b.mu.
func (b *balancer) score(c candidate, capacity capacities, adm admission) float64 {
	s := b.state(c.instanceUUID)
	load := s.cost + adm.weight()
	if b.load != nil {
		if g, ok := b.load.gauge(c.instanceUUID); ok {
			load += g.waiting + kvPenalty(g.kv)
		}
	}
	return load / (capacity.of(c) * keepFraction(c, s))
}

// busiest is the most requests any of candidates has in flight (a slow start
// ramp's target when no replica states its run slots). The caller holds
// b.mu.
func (b *balancer) busiest(candidates []candidate) int {
	n := 0
	for _, c := range candidates {
		if s, ok := b.states[c.instanceUUID]; ok {
			n = max(n, s.inflight.total)
		}
	}
	return n
}

// underSoftCap is pool less the candidates at or over their soft cap
// (softCap), filtered in place; pool itself when that leaves none. The
// caller holds b.mu.
func (b *balancer) underSoftCap(pool []candidate, capacity capacities, now time.Time) []candidate {
	busiest := b.busiest(pool)
	under := 0
	for _, c := range pool {
		s := b.state(c.instanceUUID)
		if cap, _ := b.softCap(c, s, capacity, busiest, now); cap == 0 || s.inflight.total < cap {
			under++
		}
	}
	if under == 0 || under == len(pool) {
		return pool
	}
	out := pool[:0]
	for _, c := range pool {
		s := b.state(c.instanceUUID)
		if cap, _ := b.softCap(c, s, capacity, busiest, now); cap == 0 || s.inflight.total < cap {
			out = append(out, c)
		}
	}
	return out
}

func (b *balancer) release(l *lease, outcome attemptOutcome) {
	if l == nil {
		return
	}
	l.once.Do(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		s := b.state(l.c.instanceUUID)
		s.inflight.remove(l.priority)
		if s.cost -= l.cost; s.cost < 1e-9 || s.inflight.total == 0 {
			s.cost = 0
		}
		switch outcome {
		case outcomeOK:
			s.failStreak = 0
			s.cooldownUntil = time.Time{}
		case outcomeConnFailure:
			s.failStreak++
			d := cooldownBase
			for i := 1; i < s.failStreak; i++ {
				d *= 2
				if d >= cooldownMax {
					d = cooldownMax
					break
				}
			}
			nowFn := b.now
			if nowFn == nil {
				nowFn = time.Now
			}
			s.cooldownUntil = nowFn().Add(d)
		case outcomeUpstreamUnavailable:
			s.failStreak++
			if s.failStreak >= 3 {
				nowFn := b.now
				if nowFn == nil {
					nowFn = time.Now
				}
				s.cooldownUntil = nowFn().Add(cooldownBase)
			}
		}
	})
}

func (l *lease) release(outcome attemptOutcome) {
	if l != nil && l.releaseFn != nil {
		l.releaseFn(outcome)
	}
}

// anyServing reports whether one of candidates is on an online node and out
// of a failure cool-down: one the balancer would choose on its merits rather
// than as the last thing left.
func (b *balancer) anyServing(candidates []candidate, online func(string) bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	nowFn := b.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	for _, c := range candidates {
		if (online == nil || online(c.nodeUUID)) && !now.Before(b.state(c.instanceUUID).cooldownUntil) {
			return true
		}
	}
	return false
}
