package memberstate

import "time"

// LeaderFreshAt reports whether the leader observation stands at now: a
// leader was observed within the fresh window, and the observation is not
// one this member's own step-down overrules (ADR 0146 decision 1.2).
func LeaderFreshAt(s *Snapshot, now time.Time) bool {
	if s == nil || s.Leader == 0 || s.ObservedAt.IsZero() {
		return false
	}
	if now.Sub(s.ObservedAt) > s.Timing.Fresh {
		return false
	}
	return !(s.Leader == s.Self && s.ObservationSeq <= s.StepDownFence)
}

// LeaderHeldAt reports whether the last observed leader is within the hold
// window at now. A step-down does not end it: the same member elected again
// keeps its sessions (ADR 0109 decision 1).
func LeaderHeldAt(s *Snapshot, now time.Time) bool {
	if s == nil || s.Leader == 0 || s.ObservedAt.IsZero() {
		return false
	}
	return now.Sub(s.ObservedAt) <= s.Timing.Hold
}

// Role reports whether this member acts as the leader at now. Every answer
// uses it; the snapshot's DatabaseRole is the same function at the publish,
// for edges only.
func Role(s *Snapshot, now time.Time) bool {
	return s != nil && s.Leader == s.Self && LeaderFreshAt(s, now)
}

// HoldsSessions reports whether this member keeps the agent sessions it
// holds (ADR 0109 decision 2): it observed no leader yet, or it is the
// leader it last observed and within the hold window. It reads the
// published LeaderHeld: sessions end on the edge the owner publishes.
func HoldsSessions(s *Snapshot) bool {
	return s.Leader == 0 || (s.Leader == s.Self && s.LeaderHeld)
}

// LostSessions reports whether the change from prev to cur ends the
// sessions this member holds; merged snapshots between them count.
func LostSessions(prev, cur *Snapshot) bool {
	if !HoldsSessions(cur) {
		return prev == nil || HoldsSessions(prev) || prev.LeaderEpoch != cur.LeaderEpoch
	}
	return prev != nil && HoldsSessions(prev) && prev.LeaderEpoch != cur.LeaderEpoch
}

// GainedLeadership reports whether this member starts leading at cur.
func GainedLeadership(prev, cur *Snapshot) bool {
	return cur.DatabaseRole && (prev == nil || !prev.DatabaseRole || prev.RoleEpoch != cur.RoleEpoch)
}

// CrossedLoss reports whether this member lost the role between prev and
// cur, even when it holds it again at cur.
func CrossedLoss(prev, cur *Snapshot) bool {
	return prev != nil && prev.DatabaseRole && (!cur.DatabaseRole || prev.RoleEpoch != cur.RoleEpoch)
}

// RelayTarget is the member an agent relay attaches to: the leader while the
// observation is fresh, otherwise 0, which only makes new connections wait.
func RelayTarget(s *Snapshot) uint64 {
	if s.LeaderFresh {
		return s.Leader
	}
	return 0
}

// NodeLost reports whether this member's database node has lost the
// majority, or known no leader for longer than its hold (ADR 0109 decision
// 14). A node that is not a voter is never lost.
func NodeLost(s *Snapshot, now time.Time) bool {
	n := s.NodeLeader
	if n.Known || n.NonVoter {
		return false
	}
	return n.NoMajority || now.Sub(n.Since) > s.Timing.NodeHold
}

// ProofAdmits reports whether the material proof admits business at now:
// before the admission deadline, or while a renewal bridges it.
func ProofAdmits(s *Snapshot, now time.Time) bool {
	return now.Before(s.ProofAdmitUntil) || now.Before(s.ProofBridgeUntil)
}

// proofRefusal is the refusal of a proof that does not admit at now: the
// worker's own, otherwise expired after a proof stood and missing before.
func proofRefusal(s *Snapshot) Refusal {
	switch {
	case s.ProofRefusal != RefusalNone:
		return s.ProofRefusal
	case !s.ProofAdmitUntil.IsZero():
		return RefusalProofExpired
	default:
		return RefusalProofMissing
	}
}

// Graced reports whether the proof-expiry grace window holds at now.
func Graced(s *Snapshot, now time.Time) bool {
	return now.Before(s.Hold.GraceUntil)
}

// Reopening reports whether the member reopens after a cluster upgrade at
// now.
func Reopening(s *Snapshot, now time.Time) bool {
	return now.Before(s.Hold.ReopenUntil)
}

// StorageWriteRefused reports whether business writes get 507 at now (ADR
// 0146 decision 4): this member leads, its own headroom is critical, and no
// voting peer answered ok lately. It is a state, not an attempt's outcome.
func StorageWriteRefused(s *Snapshot, now time.Time) bool {
	if !Role(s, now) || s.StorageHeadroom.Level != HeadroomCritical {
		return false
	}
	for _, peer := range s.PeerHeadroom {
		if peer.Headroom == HeadroomOK && now.Sub(peer.AnsweredAt) <= s.Timing.PeerAnswerAge {
			return false
		}
	}
	return true
}

// StarvedAt reports whether this member was judged starved within the
// starvation window before now.
func StarvedAt(s *Snapshot, now time.Time) bool {
	return !s.Starved.At.IsZero() && now.Sub(s.Starved.At) <= s.Timing.StarvedWindow
}
