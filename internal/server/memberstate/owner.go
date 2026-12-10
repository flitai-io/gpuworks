package memberstate

import (
	"log/slog"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
)

// Owner keeps a member process' snapshot. Every producer publishes through
// it, one at a time under one lock (ADR 0146 decision 1.1): the owner checks
// the producer's fence, applies the producer's fields to a copy of the
// current snapshot, derives the rest, swaps the copy in and only then closes
// the previous snapshot's channels. Nothing under the lock calls out.
type Owner struct {
	log *slog.Logger
	now func() time.Time
	// afterFunc schedules the owner's one timer; tests replace it.
	afterFunc func(time.Duration, func()) interface{ Stop() bool }

	current  atomic.Pointer[Snapshot]
	attempts atomic.Uint64

	mu sync.Mutex
	// proofProducer is the material proof worker whose publishes count.
	proofProducer, proofProducers uint64
	// nodeIdentity is the last non-zero leader the database node named.
	nodeIdentity uint64
	timer        interface{ Stop() bool }
	timerAt      time.Time
}

// New is the owner of member self at the process' storage tier. log may be
// nil.
func New(self uint64, tier storagetier.Tier, log *slog.Logger) *Owner {
	if log == nil {
		log = slog.Default()
	}
	o := &Owner{log: log, now: time.Now, afterFunc: realAfterFunc}
	now := o.now()
	o.current.Store(&Snapshot{
		Self:          self,
		Timing:        TimingFor(tier),
		ContentSince:  now,
		SessionsSince: now,
		superseded:    make(chan struct{}),
		changed:       make(chan struct{}),
		leaderChanged: make(chan struct{}),
	})
	return o
}

func realAfterFunc(d time.Duration, f func()) interface{ Stop() bool } {
	return time.AfterFunc(d, f)
}

// Load is the current snapshot: one atomic read.
func (o *Owner) Load() *Snapshot { return o.current.Load() }

// ObservationsStarted is how many leader observation attempts have begun.
func (o *Owner) ObservationsStarted() uint64 { return o.attempts.Load() }

// publish applies change to a copy of the current snapshot and publishes it.
// change returns false to drop the publish (a superseded producer, a late
// observation); nothing is published then.
func (o *Owner) publish(change func(*Snapshot) bool) bool {
	o.mu.Lock()
	prev := o.current.Load()
	next := *prev
	if !change(&next) {
		o.mu.Unlock()
		return false
	}
	now := o.now()
	contentChanged, sessionsChanged := derive(prev, &next, now)
	next.superseded = make(chan struct{})
	if contentChanged {
		next.changed = make(chan struct{})
	}
	if sessionsChanged {
		next.leaderChanged = make(chan struct{})
	}
	o.current.Store(&next)
	close(prev.superseded)
	if contentChanged {
		close(prev.changed)
	}
	if sessionsChanged {
		close(prev.leaderChanged)
	}
	o.scheduleLocked(&next, now)
	o.mu.Unlock()
	return true
}

// derive computes the derived fields of next at now and reports whether its
// content and its leadership version changed from prev.
func derive(prev, next *Snapshot, now time.Time) (content, sessions bool) {
	next.LeaderFresh = LeaderFreshAt(next, now)
	next.LeaderHeld = LeaderHeldAt(next, now)
	role := next.Leader == next.Self && next.LeaderFresh
	if prev.DatabaseRole && !role {
		next.RoleEpoch++
		// The peers' answers are the leader's poll; a member that no
		// longer leads keeps none.
		next.PeerHeadroom = nil
	}
	next.DatabaseRole = role
	if prev.Leader != 0 && next.Leader != prev.Leader {
		next.LeaderEpoch++
	}
	if prev.LeaderHeld && !next.LeaderHeld {
		next.LeaderEpoch++
	}
	sessions = prev.Leader != next.Leader || prev.LeaderFresh != next.LeaderFresh ||
		prev.LeaderHeld != next.LeaderHeld || prev.LeaderEpoch != next.LeaderEpoch ||
		prev.RoleEpoch != next.RoleEpoch || prev.DatabaseRole != next.DatabaseRole
	if sessions {
		next.SessionsVersion++
		next.SessionsSince = now
	}
	content = !reflect.DeepEqual(contentOf(prev), contentOf(next))
	if content {
		next.ContentSeq++
		next.ContentSince = now
	}
	return content, sessions
}

// contentOf is s without what a republish of the same content changes: the
// observation's time and attempt, the versions and the channels.
func contentOf(s *Snapshot) Snapshot {
	c := *s
	c.ObservedAt, c.ObservationSeq = time.Time{}, 0
	c.ContentSeq, c.ContentSince = 0, time.Time{}
	c.SessionsVersion, c.SessionsSince = 0, time.Time{}
	c.superseded, c.changed, c.leaderChanged = nil, nil, nil
	return c
}

// scheduleLocked points the owner's timer at the next moment the
// observation turns stale or out of its hold, so that the edge is
// published. Answers do not wait for it: the pure functions compare now.
func (o *Owner) scheduleLocked(s *Snapshot, now time.Time) {
	var at time.Time
	for _, edge := range []struct {
		on bool
		at time.Time
	}{
		{s.LeaderFresh, s.ObservedAt.Add(s.Timing.Fresh)},
		{s.LeaderHeld, s.ObservedAt.Add(s.Timing.Hold)},
	} {
		if edge.on && (at.IsZero() || edge.at.Before(at)) {
			at = edge.at
		}
	}
	if at.Equal(o.timerAt) {
		return
	}
	if o.timer != nil {
		o.timer.Stop()
		o.timer = nil
	}
	o.timerAt = at
	if at.IsZero() {
		return
	}
	// Just past the edge: the window includes its end.
	o.timer = o.afterFunc(at.Sub(now)+time.Millisecond, o.expire)
}

// expire publishes the snapshot again at the timer's moment; derive turns
// the expired windows into edges.
func (o *Owner) expire() {
	o.publish(func(*Snapshot) bool { return true })
}

// Attempt is one leader observation attempt.
type Attempt struct {
	Seq       uint64
	StartedAt time.Time
}

// BeginObservation takes the next attempt's number at its start.
func (o *Owner) BeginObservation() Attempt {
	return Attempt{Seq: o.attempts.Add(1), StartedAt: o.now()}
}

// Observed publishes a successful observation: leader (non-zero) and its
// term (zero when unknown). An attempt older than the current snapshot's,
// or one that began before this member's own step-down and names this
// member, is dropped.
func (o *Owner) Observed(a Attempt, leader, term uint64) bool {
	if leader == 0 {
		return false
	}
	return o.publish(func(s *Snapshot) bool {
		if a.Seq < s.ObservationSeq || (leader == s.Self && a.Seq <= s.StepDownFence) {
			return false
		}
		s.Leader, s.ObservedAt, s.ObservationSeq = leader, a.StartedAt, a.Seq
		if term != 0 {
			s.Term = term
		}
		return true
	})
}

// SteppedDown publishes this member's own step-down, from its database
// process' role records: every observation begun so far no longer makes it
// lead. A record of an earlier term than the snapshot's is about a step-down
// already past and sets no fence.
func (o *Owner) SteppedDown(term uint64) bool {
	return o.publish(func(s *Snapshot) bool {
		if term != 0 && s.Term != 0 && term < s.Term {
			return false
		}
		s.StepDownFence = o.attempts.Load()
		return true
	})
}

// NodeLeaderInput is what the adapter reads from the database node.
type NodeLeaderInput struct {
	Known, NoMajority, NonVoter bool
	Since                       time.Time
	Leader                      uint64
}

// SetNodeLeader publishes the database node's account of its leader, from
// source (the role records or the local query). The owner keeps the two
// epochs. Each publish is logged at Debug with its source; a change of
// Known at Info.
func (o *Owner) SetNodeLeader(source string, in NodeLeaderInput) {
	var before, after NodeVerdict
	published := o.publish(func(s *Snapshot) bool {
		before = s.NodeLeader
		v := NodeVerdict{Known: in.Known, Since: in.Since, NoMajority: in.NoMajority, NonVoter: in.NonVoter, Leader: in.Leader}
		v.Epoch, v.IdentityEpoch = before.Epoch, before.IdentityEpoch
		if (v.Known && !before.Known) || (v.Leader != 0 && before.Leader != 0 && v.Leader != before.Leader) {
			v.Epoch++
		}
		if v.Leader != 0 {
			if o.nodeIdentity != 0 && v.Leader != o.nodeIdentity {
				v.IdentityEpoch++
			}
			o.nodeIdentity = v.Leader
		}
		after = v
		s.NodeLeader = v
		return true
	})
	if !published {
		return
	}
	o.log.Debug("member database node leader verdict", "source", source, "known", after.Known,
		"leader", after.Leader, "no_majority_contact", after.NoMajority, "non_voter", after.NonVoter,
		"epoch", after.Epoch, "identity_epoch", after.IdentityEpoch)
	if before.Known != after.Known {
		o.log.Info("member database node leader verdict changed", "source", source, "known", after.Known,
			"leader", after.Leader, "no_majority_contact", after.NoMajority)
	}
}

// InstallGeneration publishes a newly installed business generation; its
// own facts start from zero.
func (o *Owner) InstallGeneration(seq uint64) {
	o.publish(func(s *Snapshot) bool {
		clearGeneration(s)
		s.Generation = Generation{Installed: true, Seq: seq}
		return true
	})
}

// WithdrawGeneration publishes that generation seq is withdrawn; its facts
// go with it in the same publish. A generation already replaced is ignored.
func (o *Owner) WithdrawGeneration(seq uint64) bool {
	return o.publish(func(s *Snapshot) bool {
		if s.Generation.Seq != seq || !s.Generation.Installed {
			return false
		}
		clearGeneration(s)
		s.Generation.Installed = false
		return true
	})
}

// clearGeneration zeroes the fields a business generation owns.
func clearGeneration(s *Snapshot) {
	s.Reads = Reads{}
	s.Routed, s.RouteServing, s.RouteCounted = false, false, 0
}

// generation publishes change for generation seq only while it is the one
// installed: a withdrawn generation's late publish is dropped.
func (o *Owner) generation(seq uint64, change func(*Snapshot)) bool {
	return o.publish(func(s *Snapshot) bool {
		if !s.Generation.Installed || s.Generation.Seq != seq {
			return false
		}
		change(s)
		return true
	})
}

// SetReads publishes generation seq's business read.
func (o *Owner) SetReads(seq uint64, reads Reads) bool {
	return o.generation(seq, func(s *Snapshot) { s.Reads = reads })
}

// SetRouted publishes whether generation seq takes part in the member route.
func (o *Owner) SetRouted(seq uint64, routed bool) bool {
	return o.generation(seq, func(s *Snapshot) { s.Routed = routed })
}

// SetRouteServing publishes whether generation seq's member route serves.
func (o *Owner) SetRouteServing(seq uint64, serving bool) bool {
	return o.generation(seq, func(s *Snapshot) { s.RouteServing = serving })
}

// SetRouteCounted publishes the leader generation seq's own route probe
// counted last.
func (o *Owner) SetRouteCounted(seq, leader uint64) bool {
	return o.generation(seq, func(s *Snapshot) { s.RouteCounted = leader })
}

// ProofProducer is one material proof worker's right to publish. A new
// worker's producer supersedes the one before it.
type ProofProducer uint64

// NewProofProducer supersedes every earlier proof worker's publishes.
func (o *Owner) NewProofProducer() ProofProducer {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.proofProducers++
	o.proofProducer = o.proofProducers
	return ProofProducer(o.proofProducer)
}

// SetProof publishes a proof worker's state; a superseded worker's publish
// is dropped.
func (o *Owner) SetProof(p ProofProducer, proof Proof) bool {
	return o.publish(func(s *Snapshot) bool {
		if uint64(p) != o.proofProducer {
			return false
		}
		s.ProofAdmitUntil, s.ProofBridgeUntil = proof.AdmitUntil, proof.BridgeUntil
		s.ProofRefusal, s.ProofMargin = proof.Refusal, proof.Margin
		return true
	})
}

// SetRoute publishes the route verdict on the observed leader.
func (o *Owner) SetRoute(route Route) {
	o.publish(func(s *Snapshot) bool { s.Route = route; return true })
}

// SetClockOffset publishes the clock verdict.
func (o *Owner) SetClockOffset(clock ClockOffset) {
	o.publish(func(s *Snapshot) bool { s.ClockOffset = clock; return true })
}

// SetMaintenance publishes the maintenance phase read.
func (o *Owner) SetMaintenance(phase Maintenance) {
	o.publish(func(s *Snapshot) bool { s.Maintenance = phase; return true })
}

// SetStartup publishes the process' step in starting or stopping.
func (o *Owner) SetStartup(step Startup) {
	o.publish(func(s *Snapshot) bool { s.Startup = step; return true })
}

// SetStorageHeadroom publishes this member's headroom sample.
func (o *Owner) SetStorageHeadroom(h StorageHeadroom) {
	o.publish(func(s *Snapshot) bool { s.StorageHeadroom = h; return true })
}

// SetHold publishes the upgrade's reopening and the grace window.
func (o *Owner) SetHold(h Hold) {
	o.publish(func(s *Snapshot) bool { s.Hold = h; return true })
}

// SetStarved publishes a starvation verdict.
func (o *Owner) SetStarved(st Starved) {
	o.publish(func(s *Snapshot) bool { s.Starved = st; return true })
}

// SetPeerAnswer publishes a voting peer's answer to the leader's poll. Only
// a member that leads keeps the answers.
func (o *Owner) SetPeerAnswer(peer uint64, answer PeerAnswer) bool {
	return o.publish(func(s *Snapshot) bool {
		if !s.DatabaseRole {
			return false
		}
		answers := make(map[uint64]PeerAnswer, len(s.PeerHeadroom)+1)
		for id, a := range s.PeerHeadroom {
			answers[id] = a
		}
		answers[peer] = answer
		s.PeerHeadroom = answers
		return true
	})
}
