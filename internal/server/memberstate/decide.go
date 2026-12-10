package memberstate

import (
	"slices"
	"time"
)

// Refusal is why a member does not serve. The values are the refusal codes
// the app writes in X-Gpuworks-Refusal; the app maps them to product errors.
type Refusal string

const (
	RefusalNone              Refusal = ""
	RefusalStopping          Refusal = "stopping"
	RefusalNoGeneration      Refusal = "no_business_generation"
	RefusalClusterUpgrade    Refusal = "cluster_upgrade"
	RefusalProofMissing      Refusal = "proof_missing"
	RefusalProofExpired      Refusal = "proof_expired"
	RefusalProofStopped      Refusal = "proof_stopped"
	RefusalProofHeadroom     Refusal = "proof_headroom"
	RefusalRequestDeadline   Refusal = "request_deadline"
	RefusalNoKnownLeader     Refusal = "no_known_leader"
	RefusalLeaderUnreachable Refusal = "leader_unreachable"
	RefusalClockSkew         Refusal = "clock_skew"
	RefusalForwardNotReady   Refusal = "forward_not_ready"
	RefusalStorageFull       Refusal = "storage_full"
)

// Class is a request's path class (ADR 0109 decision 4).
type Class string

const (
	ClassProbeLive     Class = "probe_live"
	ClassProbeReady    Class = "probe_ready"
	ClassProbeMember   Class = "probe_member"
	ClassPublicState   Class = "public_state"
	ClassMemberOnly    Class = "member_only"
	ClassAgentCtrl     Class = "agent_ctrl"
	ClassAgentEnroll   Class = "agent_enroll"
	ClassAgentData     Class = "agent_data"
	ClassInference     Class = "inference"
	ClassAuth          Class = "auth"
	ClassBusinessWrite Class = "business_write"
	ClassBusinessRead  Class = "business_read"
)

// Action is what Decide says to do with a request.
type Action int

const (
	Refuse Action = iota
	Serve
	Forward
)

// Decision is Decide's answer: serve here, forward to Leader, or refuse.
type Decision struct {
	Action  Action
	Leader  uint64
	Refusal Refusal
}

func refuse(r Refusal) Decision { return Decision{Action: Refuse, Refusal: r} }

// answeredAsUpgradeWhileBlocked are the refusals of a stalled proof: a proof
// blocked by peers that await the upgrade, or a reopening, answers them as
// the upgrade (ADR 0109 decision 13).
var answeredAsUpgradeWhileBlocked = []Refusal{
	RefusalProofHeadroom, RefusalProofExpired, RefusalProofMissing, RefusalProofStopped, RefusalNoGeneration,
}

// answeredAsUpgradeWhileReopening are the reopening's own besides them: a
// leader replaced last, or being elected.
var answeredAsUpgradeWhileReopening = []Refusal{RefusalNoKnownLeader, RefusalLeaderUnreachable}

// asUpgrade is the refusal a member answers with during an upgrade's
// reopening or a proof blocked by it; every other refusal keeps its own.
func asUpgrade(s *Snapshot, now time.Time, r Refusal) Refusal {
	proof := slices.Contains(answeredAsUpgradeWhileBlocked, r)
	if (proof && s.Hold.UpgradeBlocked) || ((proof || slices.Contains(answeredAsUpgradeWhileReopening, r)) && Reopening(s, now)) {
		return RefusalClusterUpgrade
	}
	return r
}

// admission is what every class needs before anything about the leader:
// the process serves, the cluster is not in maintenance, a generation is
// installed and the proof admits.
func admission(s *Snapshot, now time.Time) Refusal {
	switch {
	case s.Startup == StartupStopping:
		return RefusalStopping
	case s.Hold.ClosedForUpgrade || s.Maintenance != MaintenanceServing:
		return RefusalClusterUpgrade
	case s.Startup != StartupServing || !s.Generation.Installed:
		return RefusalNoGeneration
	case Graced(s, now):
		return RefusalProofExpired
	case !ProofAdmits(s, now):
		return proofRefusal(s)
	}
	return RefusalNone
}

// Decide answers a request of class at now: serve it here, forward it to the
// leader, or refuse it (ADR 0109 decision 3, ADR 0146 decision 2). The
// probes answer here whatever the leader; readiness has its own rule
// (Ready). It does no I/O.
func Decide(s *Snapshot, now time.Time, class Class) Decision {
	switch class {
	case ClassProbeLive, ClassPublicState, ClassProbeReady:
		return Decision{Action: Serve}
	}
	if r := admission(s, now); r != RefusalNone {
		return refuse(asUpgrade(s, now, r))
	}
	if class == ClassProbeMember {
		return Decision{Action: Serve}
	}
	if !LeaderFreshAt(s, now) {
		return refuse(asUpgrade(s, now, RefusalNoKnownLeader))
	}
	if s.Leader == s.Self {
		if class == ClassBusinessWrite && StorageWriteRefused(s, now) {
			return refuse(RefusalStorageFull)
		}
		return Decision{Action: Serve}
	}
	if !s.Routed {
		// A member without the member route serves where it is.
		return Decision{Action: Serve}
	}
	switch {
	case !s.RouteServing:
		return refuse(RefusalForwardNotReady)
	case s.Route == RouteDown:
		return refuse(asUpgrade(s, now, RefusalLeaderUnreachable))
	case s.ClockOffset.Level == ClockClosed:
		return refuse(RefusalClockSkew)
	}
	return Decision{Action: Forward, Leader: s.Leader}
}

// Ready answers readyz at now: whether an entry should send business here,
// and the refusal when not. A false answer with no refusal is a 503 without
// a code (the generation's business read has not succeeded). Unlike Decide
// it does not need a fresh leader observation (ADR 0106 decision 2); it
// needs the proof's margin, a database node that has not lost its leader
// (ADR 0109 decision 14), a route that serves, and the business read.
func Ready(s *Snapshot, now time.Time) (bool, Refusal) {
	if r := admission(s, now); r != RefusalNone {
		return false, asUpgrade(s, now, r)
	}
	if !now.Add(s.ProofMargin).Before(s.ProofAdmitUntil) {
		return false, asUpgrade(s, now, RefusalProofHeadroom)
	}
	if NodeLost(s, now) {
		return false, RefusalNoKnownLeader
	}
	if !s.Routed {
		return true, RefusalNone
	}
	if !s.RouteServing {
		return false, RefusalForwardNotReady
	}
	leads := Role(s, now)
	if !leads && LeaderFreshAt(s, now) && s.Route == RouteDown {
		return false, asUpgrade(s, now, RefusalLeaderUnreachable)
	}
	if !leads && s.ClockOffset.Level == ClockClosed {
		return false, RefusalClockSkew
	}
	switch {
	case !s.Reads.StartedAt.IsZero() && !s.Reads.LateAt.IsZero() && !now.Before(s.Reads.LateAt):
		return false, RefusalRequestDeadline
	case !s.Reads.Done || !s.Reads.OK:
		return false, RefusalNone
	}
	return true, RefusalNone
}

// Answers is the member's own report on the tokened healthz (ADR 0109
// decision 4): the same snapshot as readiness and admission.
type Answers struct {
	BusinessReady   bool
	BusinessRefusal Refusal
	// Schedulable is the computed role: this member leads now.
	Schedulable bool
	Headroom    HeadroomLevel
	// StorageWriteRefused says business writes get 507 now.
	StorageWriteRefused bool
}

// MemberAnswers is the member's report at now.
func MemberAnswers(s *Snapshot, now time.Time) Answers {
	ready, refusal := Ready(s, now)
	return Answers{
		BusinessReady:       ready,
		BusinessRefusal:     refusal,
		Schedulable:         Role(s, now),
		Headroom:            s.StorageHeadroom.Level,
		StorageWriteRefused: StorageWriteRefused(s, now),
	}
}
