// Package memberstate holds what one control-plane cluster member knows about
// serving: an immutable snapshot published by one owner per member process,
// and the pure functions that answer readiness, business admission and the
// member's own report from it (ADR 0109 decisions 1 to 3, ADR 0146).
//
// The package knows no product codes and no listener configuration: Decide
// returns this package's own refusals, which the app maps to its refusal
// codes, and listener functions are inputs. It depends on the standard
// library and storagetier only (check_architecture.sh, memberstate_deps).
package memberstate

import (
	"time"

	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
)

// Route is the member route's verdict on the leader this member observes
// (ADR 0106 decision 3).
type Route string

const (
	RouteUnknown Route = ""
	RouteUp      Route = "up"
	RouteDown    Route = "down"
)

// Startup is where the member process is in starting or stopping.
type Startup string

const (
	StartupClassifying   Startup = "classifying"
	StartupWaitingSchema Startup = "waiting_schema"
	StartupProving       Startup = "proving"
	StartupAssembling    Startup = "assembling"
	StartupServing       Startup = "serving"
	StartupStopping      Startup = "stopping"
)

// Maintenance is the cluster's maintenance phase as this member last read
// it; the values are the store's.
type Maintenance string

// MaintenanceServing is the only phase in which business is served.
const MaintenanceServing Maintenance = "serving"

// HeadroomLevel is the level of a member's data directory headroom (ADR 0109
// decision 7). The empty level is unknown: no sample yet, or a peer's answer
// that did not carry it.
type HeadroomLevel string

const (
	HeadroomUnknown  HeadroomLevel = ""
	HeadroomOK       HeadroomLevel = "ok"
	HeadroomLow      HeadroomLevel = "low"
	HeadroomCritical HeadroomLevel = "critical"
)

// ClockLevel is the verdict on this member's clock against the leader's
// (ADR 0109 decision 12). The empty level is no verdict.
type ClockLevel string

const (
	ClockUnknown ClockLevel = ""
	ClockOK      ClockLevel = "ok"
	ClockWarn    ClockLevel = "warn"
	ClockClosed  ClockLevel = "closed"
)

// Timing is the windows the pure functions compare times against; the owner
// sets it once from the process' storage tier.
type Timing struct {
	// Fresh is how long a successful leader observation stands.
	Fresh time.Duration
	// Hold is how long this member keeps its sessions as the last observed
	// leader (HoldWindow).
	Hold time.Duration
	// PeerAnswerAge is how old a peer's polled answer may be and still count.
	PeerAnswerAge time.Duration
	// StarvedWindow is how long a starvation verdict keeps a member from
	// being a handover target.
	StarvedWindow time.Duration
	// NodeHold is how long this member's database node may know no leader
	// before readiness refuses (ADR 0109 decision 14).
	NodeHold time.Duration
}

// Base windows before the tier stretches them.
const (
	baseLeaderFresh  = 3 * time.Second
	baseLeaderHold   = 10 * time.Second
	peerAnswerAge    = 60 * time.Second
	starvedTargetFor = 5 * time.Minute
	minNodeHold      = 2 * time.Second
)

// TimingFor is the timing of a tier: the observation's windows grow with the
// tier as elections do.
func TimingFor(tier storagetier.Tier) Timing {
	return Timing{
		Fresh:         tier.Stretch(baseLeaderFresh),
		Hold:          tier.Stretch(baseLeaderHold),
		PeerAnswerAge: peerAnswerAge,
		StarvedWindow: starvedTargetFor,
		NodeHold:      max(tier.ElectionTimeout(), minNodeHold),
	}
}

// NodeVerdict is this member's database node's own account of its leader
// (ADR 0109 decision 14), as the adapter converts it.
type NodeVerdict struct {
	// Known is false while the node knows no leader.
	Known bool
	// Since is when the node stopped knowing one; zero while it knows one.
	Since time.Time
	// NoMajority says the span began, or came to include, a step-down for
	// lack of a majority's contact.
	NoMajority bool
	// NonVoter says the node's own configuration names it a stand-by or a
	// spare.
	NonVoter bool
	// Leader is the leader id the node last named; zero when none.
	Leader uint64
	// Epoch advances when Known turns true, or Leader turns to another
	// non-zero id (ADR 0147 decision 10.2 reads it).
	Epoch uint64
	// IdentityEpoch advances only when the node names a non-zero leader
	// other than the last non-zero one it named; a span with no leader in
	// between does not count (ADR 0147 decision 10.3 reads it).
	IdentityEpoch uint64
}

// Generation says whether a business generation is installed, and which.
type Generation struct {
	Installed bool
	Seq       uint64
}

// Reads is the generation's background business read (ADR 0109 decision
// 14): the outcome and time of the last finished read, and the start of the
// one in progress.
type Reads struct {
	// Done says a read finished; OK is its outcome, at FinishedAt.
	Done       bool
	OK         bool
	FinishedAt time.Time
	// StartedAt is the start of the read in progress, zero when none;
	// LateAt is when it runs past its bound.
	StartedAt time.Time
	LateAt    time.Time
}

// Proof is what the material proof worker publishes (ADR 0146 decision 1.4).
type Proof struct {
	// AdmitUntil is the admission deadline: the proof's, or the deadline a
	// renewal without an answer carries over (ADR 0109 decision 11).
	AdmitUntil time.Time
	// BridgeUntil is how long a renewal in progress bridges admission; zero
	// when none does.
	BridgeUntil time.Time
	// Refusal is the refusal of the last negative verdict, or of the state
	// the worker is in when it admits nothing.
	Refusal Refusal
	// Margin is the readiness margin before AdmitUntil.
	Margin time.Duration
}

// Hold is the cluster upgrade's reopening and the proof-expiry grace window
// (ADR 0109 decisions 9 and 13).
type Hold struct {
	// ClosedForUpgrade is set while this member's business is closed for a
	// cluster upgrade; UpgradeBlocked while its proof is held up only by
	// peers that await the upgrade (rule 2).
	ClosedForUpgrade bool
	UpgradeBlocked   bool
	// ReopenUntil ends the reopening after an upgrade; zero when none.
	ReopenUntil time.Time
	// GraceUntil ends the proof-expiry grace window; zero when none.
	GraceUntil time.Time
}

// Starved is the last starvation verdict on this member (ADR 0146 decision
// 4).
type Starved struct {
	At        time.Time
	Throttled float64
}

// StorageHeadroom is this member's data directory sample (ADR 0109 decision
// 7).
type StorageHeadroom struct {
	Free, Total, Needed uint64
	Level               HeadroomLevel
	SampledAt           time.Time
}

// ClockOffset is this member's clock against the leader's (ADR 0109
// decision 12).
type ClockOffset struct {
	Offset, Bound time.Duration
	Leader        uint64
	Level         ClockLevel
}

// PeerAnswer is a voting peer's last answer to the leader's poll: its
// headroom level and its /_member/stalls answer. A field an older peer did
// not send stays unknown.
type PeerAnswer struct {
	Headroom      HeadroomLevel
	StallsKnown   bool
	Stalled       bool
	StalledSince  time.Time
	StarvedKnown  bool
	StarvedWithin bool
	AnsweredAt    time.Time
}

// Snapshot is one immutable state of the member. Nothing changes a published
// snapshot; read it with Owner.Load.
type Snapshot struct {
	Self        uint64
	Leader      uint64
	LeaderEpoch uint64
	Term        uint64
	// ObservedAt is when the last successful observation began.
	ObservedAt time.Time
	// ObservationSeq is the attempt the observation came from.
	ObservationSeq uint64
	// StepDownFence is the attempt count when this member's node last
	// stepped down: an observation no later than it does not make this
	// member lead.
	StepDownFence uint64

	ContentSeq      uint64
	ContentSince    time.Time
	SessionsVersion uint64
	SessionsSince   time.Time

	// LeaderFresh, LeaderHeld and DatabaseRole are the edges as of the
	// publish; answers compute them from now (LeaderFreshAt, Role).
	LeaderFresh  bool
	LeaderHeld   bool
	DatabaseRole bool
	RoleEpoch    uint64

	Timing          Timing
	Route           Route
	ClockOffset     ClockOffset
	Maintenance     Maintenance
	Startup         Startup
	StorageHeadroom StorageHeadroom
	NodeLeader      NodeVerdict
	Generation      Generation
	// The material proof, as Proof publishes it.
	ProofAdmitUntil  time.Time
	ProofBridgeUntil time.Time
	ProofRefusal     Refusal
	ProofMargin      time.Duration
	Hold             Hold
	Starved          Starved
	// PeerHeadroom is shared between snapshots that did not change it;
	// never write to it.
	PeerHeadroom map[uint64]PeerAnswer

	// The generation's own facts, zero again when it is withdrawn.
	Reads        Reads
	Routed       bool
	RouteServing bool
	RouteCounted uint64

	superseded    chan struct{}
	changed       chan struct{}
	leaderChanged chan struct{}
}

// Superseded is closed when the next snapshot is published.
func (s *Snapshot) Superseded() <-chan struct{} { return s.superseded }

// Changed is closed when a snapshot with different content is published:
// any field but ObservedAt and ObservationSeq.
func (s *Snapshot) Changed() <-chan struct{} { return s.changed }

// LeaderChanged is closed when SessionsVersion advances.
func (s *Snapshot) LeaderChanged() <-chan struct{} { return s.leaderChanged }
