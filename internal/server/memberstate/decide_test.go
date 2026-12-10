package memberstate

import (
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
)

var testNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// open is a member that serves: it leads by a fresh observation, its proof
// admits with the margin left, its node knows a leader and its route and
// business read are up.
func open() *Snapshot {
	return &Snapshot{
		Self: self, Leader: self, ObservedAt: testNow, ObservationSeq: 1,
		Timing:          TimingFor(storagetier.Standard),
		Startup:         StartupServing,
		Maintenance:     MaintenanceServing,
		Generation:      Generation{Installed: true, Seq: 1},
		ProofAdmitUntil: testNow.Add(time.Minute), ProofMargin: 5 * time.Second,
		NodeLeader: NodeVerdict{Known: true, Leader: self},
		Routed:     true, RouteServing: true, Route: RouteUp,
		Reads:           Reads{Done: true, OK: true, FinishedAt: testNow},
		StorageHeadroom: StorageHeadroom{Level: HeadroomOK},
	}
}

// The answers on each fact of the snapshot (ADR 0109 decision 3, ADR 0146
// decision 2).
func TestDecideAndReadyOnEachFact(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Snapshot)
		class  Class
		decide Decision
		ready  bool
		reason Refusal
	}{
		{"open, leads", func(*Snapshot) {}, ClassBusinessRead, Decision{Action: Serve}, true, ""},
		{"open, follows", func(s *Snapshot) { s.Leader = other }, ClassBusinessWrite, Decision{Action: Forward, Leader: other}, true, ""},
		{"stopping", func(s *Snapshot) { s.Startup = StartupStopping }, ClassBusinessRead, refuse(RefusalStopping), false, RefusalStopping},
		{"still assembling", func(s *Snapshot) { s.Startup = StartupAssembling }, ClassBusinessRead, refuse(RefusalNoGeneration), false, RefusalNoGeneration},
		{"upgrading", func(s *Snapshot) { s.Maintenance = "upgrading" }, ClassAuth, refuse(RefusalClusterUpgrade), false, RefusalClusterUpgrade},
		{"closed for an upgrade", func(s *Snapshot) { s.Hold.ClosedForUpgrade = true }, ClassBusinessRead, refuse(RefusalClusterUpgrade), false, RefusalClusterUpgrade},
		{"no generation", func(s *Snapshot) { s.Generation.Installed = false }, ClassBusinessRead, refuse(RefusalNoGeneration), false, RefusalNoGeneration},
		{"grace window", func(s *Snapshot) { s.Hold.GraceUntil = testNow.Add(time.Second) }, ClassBusinessRead, refuse(RefusalProofExpired), false, RefusalProofExpired},
		{"no proof yet", func(s *Snapshot) { s.ProofAdmitUntil = time.Time{} }, ClassBusinessRead, refuse(RefusalProofMissing), false, RefusalProofMissing},
		{"proof expired", func(s *Snapshot) { s.ProofAdmitUntil = testNow }, ClassBusinessRead, refuse(RefusalProofExpired), false, RefusalProofExpired},
		{"proof refused", func(s *Snapshot) { s.ProofAdmitUntil, s.ProofRefusal = time.Time{}, "member_revoked" }, ClassBusinessRead, refuse("member_revoked"), false, "member_revoked"},
		{"proof margin", func(s *Snapshot) { s.ProofAdmitUntil = testNow.Add(time.Second) }, ClassBusinessRead, Decision{Action: Serve}, false, RefusalProofHeadroom},
		{"proof bridged", func(s *Snapshot) { s.ProofAdmitUntil, s.ProofBridgeUntil = testNow, testNow.Add(time.Second) }, ClassBusinessRead, Decision{Action: Serve}, false, RefusalProofHeadroom},
		{"stale observation", func(s *Snapshot) { s.ObservedAt = testNow.Add(-4 * time.Second) }, ClassBusinessRead, refuse(RefusalNoKnownLeader), true, ""},
		{"node lost the majority", func(s *Snapshot) { s.NodeLeader = NodeVerdict{NoMajority: true, Since: testNow} }, ClassBusinessRead, Decision{Action: Serve}, false, RefusalNoKnownLeader},
		{"node without a leader past the hold", func(s *Snapshot) { s.NodeLeader = NodeVerdict{Since: testNow.Add(-time.Minute)} }, ClassBusinessRead, Decision{Action: Serve}, false, RefusalNoKnownLeader},
		{"node without a leader within the hold", func(s *Snapshot) { s.NodeLeader = NodeVerdict{Since: testNow} }, ClassBusinessRead, Decision{Action: Serve}, true, ""},
		{"non-voter node", func(s *Snapshot) { s.NodeLeader = NodeVerdict{NonVoter: true, Since: testNow.Add(-time.Hour)} }, ClassBusinessRead, Decision{Action: Serve}, true, ""},
		{"route not serving, follows", func(s *Snapshot) { s.Leader, s.RouteServing = other, false }, ClassBusinessRead, refuse(RefusalForwardNotReady), false, RefusalForwardNotReady},
		{"route not serving, leads", func(s *Snapshot) { s.RouteServing = false }, ClassBusinessRead, Decision{Action: Serve}, false, RefusalForwardNotReady},
		{"not routed, follows", func(s *Snapshot) { s.Leader, s.Routed, s.RouteServing = other, false, false }, ClassBusinessRead, Decision{Action: Serve}, true, ""},
		{"route down", func(s *Snapshot) { s.Leader, s.Route = other, RouteDown }, ClassBusinessRead, refuse(RefusalLeaderUnreachable), false, RefusalLeaderUnreachable},
		{"route down, observation stale", func(s *Snapshot) {
			s.Leader, s.Route, s.ObservedAt = other, RouteDown, testNow.Add(-4*time.Second)
		}, ClassBusinessRead, refuse(RefusalNoKnownLeader), true, ""},
		{"clock closed, follows", func(s *Snapshot) { s.Leader, s.ClockOffset.Level = other, ClockClosed }, ClassBusinessRead, refuse(RefusalClockSkew), false, RefusalClockSkew},
		{"clock closed, leads", func(s *Snapshot) { s.ClockOffset.Level = ClockClosed }, ClassBusinessRead, Decision{Action: Serve}, true, ""},
		{"read failed", func(s *Snapshot) { s.Reads.OK = false }, ClassBusinessRead, Decision{Action: Serve}, false, ""},
		{"no read yet", func(s *Snapshot) { s.Reads = Reads{StartedAt: testNow, LateAt: testNow.Add(time.Second)} }, ClassBusinessRead, Decision{Action: Serve}, false, ""},
		{"read late", func(s *Snapshot) { s.Reads.StartedAt, s.Reads.LateAt = testNow.Add(-5*time.Second), testNow }, ClassBusinessRead, Decision{Action: Serve}, false, RefusalRequestDeadline},
		{"storage full, write", func(s *Snapshot) { s.StorageHeadroom.Level = HeadroomCritical }, ClassBusinessWrite, refuse(RefusalStorageFull), true, ""},
		{"storage full, auth", func(s *Snapshot) { s.StorageHeadroom.Level = HeadroomCritical }, ClassAuth, Decision{Action: Serve}, true, ""},
		{"storage full, inference", func(s *Snapshot) { s.StorageHeadroom.Level = HeadroomCritical }, ClassInference, Decision{Action: Serve}, true, ""},
		{"reopening, no leader", func(s *Snapshot) {
			s.Hold.ReopenUntil, s.ObservedAt = testNow.Add(time.Second), testNow.Add(-4*time.Second)
		}, ClassBusinessRead, refuse(RefusalClusterUpgrade), true, ""},
		{"reopening, clock closed", func(s *Snapshot) {
			s.Hold.ReopenUntil, s.Leader, s.ClockOffset.Level = testNow.Add(time.Second), other, ClockClosed
		}, ClassBusinessRead, refuse(RefusalClockSkew), false, RefusalClockSkew},
		{"blocked proof", func(s *Snapshot) { s.Hold.UpgradeBlocked, s.ProofAdmitUntil = true, testNow }, ClassBusinessRead, refuse(RefusalClusterUpgrade), false, RefusalClusterUpgrade},
		{"probe member while no leader", func(s *Snapshot) { s.ObservedAt = time.Time{} }, ClassProbeMember, Decision{Action: Serve}, true, ""},
		{"probe member while closed", func(s *Snapshot) { s.Generation.Installed = false }, ClassProbeMember, refuse(RefusalNoGeneration), false, RefusalNoGeneration},
		{"liveness while closed", func(s *Snapshot) { s.Startup = StartupStopping }, ClassProbeLive, Decision{Action: Serve}, false, RefusalStopping},
	} {
		s := open()
		tc.change(s)
		if got := Decide(s, testNow, tc.class); got != tc.decide {
			t.Errorf("%s: Decide = %+v, want %+v", tc.name, got, tc.decide)
		}
		if ready, reason := Ready(s, testNow); ready != tc.ready || reason != tc.reason {
			t.Errorf("%s: Ready = %t %q, want %t %q", tc.name, ready, reason, tc.ready, tc.reason)
		}
	}
}

// Ready true means business is served or forwarded now, with the same
// snapshot: the only exceptions are a stale leader observation (readiness
// does not need it) and a full disk for business writes (ADR 0109 decision
// 3). Every combination of the facts is tried.
func TestReadyNeverSaysYesToARefusedRequest(t *testing.T) {
	facts := []func(*Snapshot){
		func(s *Snapshot) { s.Leader = other },
		func(s *Snapshot) { s.ObservedAt = testNow.Add(-4 * time.Second) },
		func(s *Snapshot) { s.Route = RouteDown },
		func(s *Snapshot) { s.RouteServing = false },
		func(s *Snapshot) { s.Routed = false },
		func(s *Snapshot) { s.ClockOffset.Level = ClockClosed },
		func(s *Snapshot) { s.ProofAdmitUntil = testNow.Add(time.Second) },
		func(s *Snapshot) { s.ProofAdmitUntil, s.ProofBridgeUntil = testNow, testNow.Add(time.Second) },
		func(s *Snapshot) { s.StorageHeadroom.Level = HeadroomCritical },
		func(s *Snapshot) { s.Hold.ReopenUntil = testNow.Add(time.Second) },
		func(s *Snapshot) { s.NodeLeader = NodeVerdict{NoMajority: true} },
		func(s *Snapshot) { s.Reads.OK = false },
	}
	for mask := range 1 << len(facts) {
		s := open()
		for i, fact := range facts {
			if mask&(1<<i) != 0 {
				fact(s)
			}
		}
		ready, _ := Ready(s, testNow)
		if !ready {
			continue
		}
		for _, class := range []Class{ClassBusinessRead, ClassBusinessWrite, ClassAuth, ClassInference, ClassAgentCtrl} {
			d := Decide(s, testNow, class)
			if d.Action != Refuse {
				continue
			}
			stale := !LeaderFreshAt(s, testNow) && (d.Refusal == RefusalNoKnownLeader || d.Refusal == RefusalClusterUpgrade)
			full := class == ClassBusinessWrite && d.Refusal == RefusalStorageFull
			if !stale && !full {
				t.Fatalf("facts %b, %s: ready but refused %q", mask, class, d.Refusal)
			}
		}
	}
}

// A business write gets 507 only while this member leads, its headroom is
// critical and no voting peer answered ok within the answer age.
func TestStorageWriteRefusalIsAState(t *testing.T) {
	s := open()
	s.StorageHeadroom.Level = HeadroomCritical
	if !StorageWriteRefused(s, testNow) {
		t.Fatal("a critical leader with no peer answer accepts writes")
	}
	s.PeerHeadroom = map[uint64]PeerAnswer{other: {Headroom: HeadroomOK, AnsweredAt: testNow.Add(-61 * time.Second)}}
	if !StorageWriteRefused(s, testNow) {
		t.Fatal("an answer older than the answer age counted")
	}
	s.PeerHeadroom = map[uint64]PeerAnswer{other: {Headroom: HeadroomOK, AnsweredAt: testNow.Add(-time.Second)}, third: {Headroom: HeadroomLow, AnsweredAt: testNow}}
	if StorageWriteRefused(s, testNow) {
		t.Fatal("a peer answering ok did not end the refusal")
	}
	s.PeerHeadroom = nil
	s.Leader = other
	if StorageWriteRefused(s, testNow) {
		t.Fatal("a member that does not lead refuses writes")
	}
}

// A member that stops leading keeps no peer answers, and a member that does
// not lead takes none.
func TestPeerAnswersBelongToTheLeader(t *testing.T) {
	o, clock, _ := newTestOwner(t)
	if o.SetPeerAnswer(other, PeerAnswer{Headroom: HeadroomOK}) {
		t.Fatal("a member that does not lead took a peer answer")
	}
	observe(o, self)
	o.SetPeerAnswer(other, PeerAnswer{Headroom: HeadroomOK, AnsweredAt: clock.now()})
	kept := o.Load().PeerHeadroom
	o.SetPeerAnswer(third, PeerAnswer{Headroom: HeadroomLow, AnsweredAt: clock.now()})
	if len(kept) != 1 || len(o.Load().PeerHeadroom) != 2 {
		t.Fatal("a published snapshot's answers were written to")
	}
	observe(o, other)
	if o.Load().PeerHeadroom != nil {
		t.Fatal("the answers outlived the role")
	}
}

// The leadership edges as 0109 decision 2 defines them, including merged
// snapshots.
func TestLeadershipEdges(t *testing.T) {
	leads := func(epoch, roleEpoch uint64) *Snapshot {
		return &Snapshot{Self: self, Leader: self, LeaderFresh: true, LeaderHeld: true, DatabaseRole: true, LeaderEpoch: epoch, RoleEpoch: roleEpoch}
	}
	follows := func(epoch, roleEpoch uint64) *Snapshot {
		return &Snapshot{Self: self, Leader: other, LeaderFresh: true, LeaderHeld: true, LeaderEpoch: epoch, RoleEpoch: roleEpoch}
	}
	for _, tc := range []struct {
		name                  string
		prev, cur             *Snapshot
		lost, gained, crossed bool
	}{
		{"first, leads", nil, leads(0, 0), false, true, false},
		{"first, follows", nil, follows(0, 0), true, false, false},
		{"keeps leading", leads(0, 0), leads(0, 0), false, false, false},
		{"loses to another", leads(0, 0), follows(1, 1), true, false, true},
		{"lost and regained, merged", leads(0, 0), leads(0, 1), false, true, true},
		{"another led between, merged", leads(0, 0), leads(2, 1), true, true, true},
		{"follows another leader", follows(1, 0), follows(2, 0), true, false, false},
	} {
		if got := LostSessions(tc.prev, tc.cur); got != tc.lost {
			t.Errorf("%s: LostSessions %t", tc.name, got)
		}
		if got := GainedLeadership(tc.prev, tc.cur); got != tc.gained {
			t.Errorf("%s: GainedLeadership %t", tc.name, got)
		}
		if got := CrossedLoss(tc.prev, tc.cur); got != tc.crossed {
			t.Errorf("%s: CrossedLoss %t", tc.name, got)
		}
	}
	stale := follows(0, 0)
	stale.LeaderFresh = false
	if RelayTarget(stale) != 0 || RelayTarget(follows(0, 0)) != other {
		t.Fatal("RelayTarget does not follow the fresh observation")
	}
}
