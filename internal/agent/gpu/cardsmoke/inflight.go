package cardsmoke

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// Which cards a check is on right now, or was on a moment ago.
//
// A check is a process holding the card for its duration: a context, a small
// allocation, for a container also its start. Two other things on the node
// look at the same card meanwhile and must not mistake it for something else:
//
//   - The occupancy report lists the processes on each card. One that reads
//     the list while the check runs sees a process on a card no instance holds,
//     and would report it as used outside the platform (Touched).
//   - The engine starting an instance on the card. On a card its runtime lets
//     only one process open at a time (an Ascend die without device-share), the
//     engine's start and the check would fail each other (WaitIdle). Background
//     checks yield to a starting instance rather than making it wait out their
//     full budget or probing its remaining cards alongside it.
//
// An attempt counts from before the process starts until it has returned, so
// one abandoned at the deadline and still stuck in the driver stays in flight.

type attemptCancel struct {
	cancel  context.CancelFunc
	yielded *atomic.Bool
}

// attemptLog is the in-flight and recently ended attempts by card.
type attemptLog struct {
	mu           sync.Mutex
	inFlight     map[string]int
	ended        map[string]time.Time
	nextID       uint64
	cancels      map[string]map[uint64]attemptCancel
	yieldSeq     uint64
	lastYield    map[string]uint64
	lastYieldAll uint64
}

// Begin marks an attempt on the card as started and returns the function that
// marks it ended. Doctor's checks go through it too, so they are seen the same
// way as the periodic ones.
func (r *Runner) Begin(ident string) (end func()) {
	end, _, _ = r.beginAttempt(ident, nil, 0)
	return end
}

// beginAttempt marks an attempt on ident in flight. When cancel is non-nil,
// it checks l.lastYield[ident] > startSeq under the same lock as inFlight and
// cancels so a check cannot slip in after WaitIdle saw the card idle; if
// already yielded, it cancels immediately without incrementing inFlight and
// reports alreadyYielded = true.
func (r *Runner) beginAttempt(ident string, cancel context.CancelFunc, startSeq uint64) (end func(), yielded func() bool, alreadyYielded bool) {
	if r == nil {
		return func() {}, func() bool { return false }, false
	}
	l := &r.attempts
	var id uint64
	var y *atomic.Bool
	l.mu.Lock()
	if cancel != nil && max(l.lastYield[ident], l.lastYieldAll) > startSeq {
		l.mu.Unlock()
		cancel()
		return func() {}, func() bool { return true }, true
	}
	if l.inFlight == nil {
		l.inFlight, l.ended = map[string]int{}, map[string]time.Time{}
	}
	l.inFlight[ident]++
	if cancel != nil {
		if l.cancels == nil {
			l.cancels = map[string]map[uint64]attemptCancel{}
		}
		if l.cancels[ident] == nil {
			l.cancels[ident] = map[uint64]attemptCancel{}
		}
		l.nextID++
		id = l.nextID
		y = &atomic.Bool{}
		l.cancels[ident][id] = attemptCancel{cancel: cancel, yielded: y}
	}
	l.mu.Unlock()
	var once sync.Once
	end = func() {
		once.Do(func() {
			l.mu.Lock()
			if l.inFlight[ident]--; l.inFlight[ident] <= 0 {
				delete(l.inFlight, ident)
			}
			if id != 0 && l.cancels[ident] != nil {
				delete(l.cancels[ident], id)
				if len(l.cancels[ident]) == 0 {
					delete(l.cancels, ident)
				}
			}
			l.ended[ident] = r.cfg.Now()
			l.mu.Unlock()
		})
	}
	yielded = func() bool { return y != nil && y.Load() }
	return end, yielded, false
}

// YieldSeq returns the current monotonic yield sequence number. A caller
// launching CheckNowSince in a goroutine captures it synchronously before
// spawning the goroutine so a WaitIdle that arrives before the goroutine is
// scheduled still suppresses that CheckNow wave.
func (r *Runner) YieldSeq() uint64 {
	if r == nil {
		return 0
	}
	r.attempts.mu.Lock()
	defer r.attempts.mu.Unlock()
	return r.attempts.yieldSeq
}

func (r *Runner) yieldedSince(ident string, since uint64) bool {
	if r == nil {
		return false
	}
	r.attempts.mu.Lock()
	defer r.attempts.mu.Unlock()
	return max(r.attempts.lastYield[ident], r.attempts.lastYieldAll) > since
}

// yieldChecks cancels any cancellable background checks currently on idents.
// When bump is true it also advances the yield sequence for idents so a
// CheckNow or RunOnce round already underway skips the remaining cards that
// belong to this starting instance.
func (r *Runner) yieldChecks(idents []string, bump bool) {
	l := &r.attempts
	var toCancel []context.CancelFunc
	l.mu.Lock()
	if bump {
		l.yieldSeq++
		if l.lastYield == nil {
			l.lastYield = map[string]uint64{}
		}
		for _, ident := range idents {
			l.lastYield[ident] = l.yieldSeq
		}
	}
	for _, ident := range idents {
		entries := l.cancels[ident]
		if len(entries) == 0 {
			continue
		}
		for _, entry := range entries {
			entry.yielded.Store(true)
			toCancel = append(toCancel, entry.cancel)
		}
		delete(l.cancels, ident)
	}
	l.mu.Unlock()
	for _, cancel := range toCancel {
		cancel()
	}
}

// Touched reports whether a check is on the card now, or ended within grace.
// What the vendor tool listed a few seconds ago (npu-smi's table is reused
// for five) can still show the check's process.
func (r *Runner) Touched(ident string, grace time.Duration) bool {
	if r == nil {
		return false
	}
	l := &r.attempts
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inFlight[ident] > 0 {
		return true
	}
	ended, ok := l.ended[ident]
	return ok && r.cfg.Now().Sub(ended) < grace
}

// WaitIdle cancels any background runtime check running on idents, marks
// idents as claimed so in-progress CheckNow/RunOnce loops skip their
// remaining cards, and waits until no check is on any of the cards for at
// most limit. A check takes well under a second on a healthy card; one stuck
// in the driver is not waited out.
func (r *Runner) WaitIdle(ctx context.Context, idents []string, limit time.Duration) bool {
	if r == nil || len(idents) == 0 {
		return true
	}
	r.yieldChecks(idents, true)
	deadline := time.Now().Add(limit)
	for {
		busy := false
		r.attempts.mu.Lock()
		for _, ident := range idents {
			busy = busy || r.attempts.inFlight[ident] > 0
		}
		r.attempts.mu.Unlock()
		if !busy {
			return true
		}
		// Cancel any cancellable check that slipped in before our first check.
		r.yieldChecks(idents, false)
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// yieldAll cancels every cancellable background check currently in flight.
// When bump is true it also advances lastYieldAll under attempts.mu so any
// RunOnce, CheckNowSince, or wide-recheck wave that started before WaitIdleAll
// is atomically suppressed when it reaches beginAttempt or yieldedSince.
func (r *Runner) yieldAll(bump bool) {
	l := &r.attempts
	var toCancel []context.CancelFunc
	l.mu.Lock()
	if bump {
		l.yieldSeq++
		l.lastYieldAll = l.yieldSeq
	}
	for ident, entries := range l.cancels {
		for _, entry := range entries {
			entry.yielded.Store(true)
			toCancel = append(toCancel, entry.cancel)
		}
		delete(l.cancels, ident)
	}
	l.mu.Unlock()
	for _, cancel := range toCancel {
		cancel()
	}
}

// WaitIdleAll cancels all cancellable runtime checks currently in flight,
// fences any in-progress check waves from starting new attempts, and waits
// until no check is running on any card for at most limit. Used before
// host-level device topology maintenance such as SR-IOV VF pool reconfiguration.
func (r *Runner) WaitIdleAll(ctx context.Context, limit time.Duration) bool {
	if r == nil {
		return true
	}
	r.yieldAll(true)
	deadline := time.Now().Add(limit)
	for {
		busy := false
		r.attempts.mu.Lock()
		for _, n := range r.attempts.inFlight {
			if n > 0 {
				busy = true
				break
			}
		}
		r.attempts.mu.Unlock()
		if !busy {
			return true
		}
		r.yieldAll(false)
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}
