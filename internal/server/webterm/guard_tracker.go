package webterm

import (
	"fmt"
	"sync"
	"time"
)

const (
	trackerCapacity    = 4096
	trackerRetention   = 2 * time.Hour
	strikeDecayWindow  = 2 * time.Hour
	fanoutWindow       = 5 * time.Minute
	fanoutStepUpNodes  = 4 // >4 distinct host nodes in 5m forces fresh step-up
	fanoutHardMaxNodes = 8 // >8 distinct host nodes in 5m blocks opening
)

var backoffLadder = [...]time.Duration{
	1 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	60 * time.Minute,
}

type cooldownEntry struct {
	strikes      int
	blockedUntil time.Time
	lastStrikeAt time.Time
	touched      time.Time
}

type fanoutEntry struct {
	nodes map[string]time.Time
	// wideSince is when the user first asked for more nodes than
	// fanoutStepUpNodes, zero while they are at or below it. A verification
	// after it covers the rest of the burst.
	wideSince time.Time
	touched   time.Time
}

// AdmissionCheck describes whether a user may open a terminal on nodeUUID now.
type AdmissionCheck struct {
	// BlockedUntil, when non-zero and in the future, means the caller is under
	// guard cooldown or fan-out rate limit and must wait.
	BlockedUntil time.Time
	// ReasonCode is "cooldown" or "fanout" when BlockedUntil is set.
	ReasonCode string
	// StepUpSince, when non-zero, means cross-node fan-out exceeded the soft
	// threshold at that time: a step-up verified before it does not count.
	StepUpSince time.Time
	// DistinctNodes is how many distinct host nodes this user opened recently.
	DistinctNodes int
}

// Tracker holds bounded in-memory cooldown and cross-node fan-out state.
// State is intentionally process-local and never persisted per event.
type Tracker struct {
	mu        sync.Mutex
	now       func() time.Time
	cooldowns map[string]*cooldownEntry
	fanouts   map[uint]*fanoutEntry
	nextSweep time.Time
}

// NewTracker builds a Tracker using clock (or time.Now when nil).
func NewTracker(clock func() time.Time) *Tracker {
	if clock == nil {
		clock = time.Now
	}
	return &Tracker{
		now:       clock,
		cooldowns: make(map[string]*cooldownEntry),
		fanouts:   make(map[uint]*fanoutEntry),
	}
}

func (t *Tracker) clock() time.Time {
	if t.now != nil {
		return t.now().UTC()
	}
	return time.Now().UTC()
}

// CheckAdmission checks cooldowns and (for host targets) cross-node fan-out.
// It counts nodeUUID without recording it as opened, so a preflight may call it;
// it only notes when the soft threshold was first exceeded.
func (t *Tracker) CheckAdmission(userID uint, nodeUUID string, isHost bool) AdmissionCheck {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	t.sweepLocked(now)

	res := AdmissionCheck{}
	for _, key := range cooldownKeys(userID, nodeUUID) {
		if e := t.cooldowns[key]; e != nil && now.Before(e.blockedUntil) {
			if e.blockedUntil.After(res.BlockedUntil) {
				res.BlockedUntil = e.blockedUntil
				res.ReasonCode = "cooldown"
			}
		}
	}
	if !res.BlockedUntil.IsZero() {
		return res
	}
	if !isHost || userID == 0 || nodeUUID == "" {
		return res
	}
	count := t.countDistinctNodesLocked(userID, nodeUUID, now)
	res.DistinctNodes = count
	if count > fanoutHardMaxNodes {
		res.BlockedUntil = now.Add(backoffLadder[0])
		res.ReasonCode = "fanout"
	} else if fe := t.fanouts[userID]; count > fanoutStepUpNodes {
		if fe.wideSince.IsZero() {
			fe.wideSince = now
		}
		res.StepUpSince = fe.wideSince
	} else if fe != nil && len(fe.nodes) < fanoutStepUpNodes {
		fe.wideSince = time.Time{} // the burst is over
	}
	return res
}

// RecordOpen records a newly opened host terminal for cross-node fan-out tracking.
func (t *Tracker) RecordOpen(userID uint, nodeUUID string, isHost bool) {
	if !isHost || userID == 0 || nodeUUID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	t.sweepLocked(now)
	fe := t.fanouts[userID]
	if fe == nil {
		if len(t.fanouts) >= trackerCapacity {
			return
		}
		fe = &fanoutEntry{nodes: make(map[string]time.Time)}
		t.fanouts[userID] = fe
	}
	pruneNodes(fe.nodes, now)
	fe.nodes[nodeUUID] = now
	fe.touched = now
}

// RecordViolation applies an exponential backoff cooldown for userID (and
// userID+nodeUUID). Severe active attacks advance the ladder faster.
// Returns the new cooldown duration and expiry timestamp.
func (t *Tracker) RecordViolation(userID uint, nodeUUID string, severe bool) (time.Duration, time.Time) {
	if userID == 0 {
		return 0, time.Time{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	t.sweepLocked(now)

	var maxDur time.Duration
	var maxUntil time.Time
	step := 1
	if severe {
		step = 2
	}
	for _, key := range cooldownKeys(userID, nodeUUID) {
		e := t.cooldowns[key]
		if e == nil {
			if len(t.cooldowns) >= trackerCapacity {
				// Fail closed with minimum backoff without evicting active penalties.
				until := now.Add(backoffLadder[0])
				if until.After(maxUntil) {
					maxDur = backoffLadder[0]
					maxUntil = until
				}
				continue
			}
			e = &cooldownEntry{}
			t.cooldowns[key] = e
		}
		// Decay strikes naturally after quiet periods.
		if !e.lastStrikeAt.IsZero() && now.Sub(e.lastStrikeAt) >= strikeDecayWindow {
			decays := int(now.Sub(e.lastStrikeAt) / strikeDecayWindow)
			e.strikes -= decays
			if e.strikes < 0 {
				e.strikes = 0
			}
		}
		e.strikes += step
		idx := e.strikes - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(backoffLadder) {
			idx = len(backoffLadder) - 1
		}
		dur := backoffLadder[idx]
		until := now.Add(dur)
		if until.After(e.blockedUntil) {
			e.blockedUntil = until
		}
		e.lastStrikeAt = now
		e.touched = now
		if e.blockedUntil.After(maxUntil) {
			maxUntil = e.blockedUntil
			maxDur = dur
		}
	}
	return maxDur, maxUntil
}

// ClearCooldown removes cooldown records for userID (for admin recovery/tests).
func (t *Tracker) ClearCooldown(userID uint) {
	t.mu.Lock()
	defer t.mu.Unlock()
	prefix := fmt.Sprintf("u:%d", userID)
	for k := range t.cooldowns {
		if k == prefix || len(k) > len(prefix)+1 && k[:len(prefix)+1] == prefix+":" {
			delete(t.cooldowns, k)
		}
	}
}

func cooldownKeys(userID uint, nodeUUID string) []string {
	uKey := fmt.Sprintf("u:%d", userID)
	if nodeUUID == "" {
		return []string{uKey}
	}
	return []string{uKey, fmt.Sprintf("u:%d:n:%s", userID, nodeUUID)}
}

func (t *Tracker) countDistinctNodesLocked(userID uint, nextNode string, now time.Time) int {
	fe := t.fanouts[userID]
	if fe == nil {
		return 1
	}
	pruneNodes(fe.nodes, now)
	if _, exists := fe.nodes[nextNode]; exists {
		return len(fe.nodes)
	}
	return len(fe.nodes) + 1
}

func pruneNodes(nodes map[string]time.Time, now time.Time) {
	for id, ts := range nodes {
		if now.Sub(ts) > fanoutWindow {
			delete(nodes, id)
		}
	}
}

func (t *Tracker) sweepLocked(now time.Time) {
	if now.Before(t.nextSweep) {
		return
	}
	for k, e := range t.cooldowns {
		if now.After(e.blockedUntil) && now.Sub(e.touched) >= trackerRetention {
			delete(t.cooldowns, k)
		}
	}
	for uid, fe := range t.fanouts {
		pruneNodes(fe.nodes, now)
		if len(fe.nodes) == 0 && now.Sub(fe.touched) >= fanoutWindow {
			delete(t.fanouts, uid)
		}
	}
	t.nextSweep = now.Add(time.Minute)
}
