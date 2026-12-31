//go:build linux && dqlite

package app

import (
	"context"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/accessaddress"
	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/cluster"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// memberReadiness is what a member's readyz answers from beyond its proof
// (ADR 0109 decision 14): its own database node's account of its leader and
// the business read made in the background. Answering reads both from
// memory and does no I/O.
type memberReadiness struct {
	// node is what this member's database node says about its leader.
	node func() cluster.NodeLeader
	// hold is how long the node may know no leader before readyz answers
	// 503: max(the tier's election timeout, 2 s).
	hold time.Duration
	// reads is the generation's background business read.
	reads *businessReadsProbe
	now   func() time.Time
	log   *slog.Logger
	// lost and catchingUp are the node verdicts readyz answered last, so a
	// change is logged once.
	lost       atomic.Bool
	catchingUp atomic.Bool
	// running says the business reads run; until they do readyz reads
	// for itself, as a server that is no member does.
	running atomic.Bool
}

// newMemberReadiness is the readiness of a member on st, at this process's
// storage tier.
func newMemberReadiness(st *store.Store, log *slog.Logger) *memberReadiness {
	tier := cluster.ProcessStorageTier()
	return &memberReadiness{
		node:  st.DatabaseNodeLeader,
		hold:  cluster.NodeLeaderHold(tier),
		reads: newBusinessReadsProbe(st.CheckBusinessReads, materialProofTimingFor(tier).ReadBound()),
		now:   time.Now,
		log:   log,
	}
}

// begin marks the business reads as running, before run starts them, so
// that no readyz in between reads for itself; false when there are none.
func (m *memberReadiness) begin() bool {
	if m == nil || m.reads == nil {
		return false
	}
	m.running.Store(true)
	return true
}

// run makes the business reads until ctx ends, after begin. The member's
// route runs it for as long as it serves, beside its leader observation.
func (m *memberReadiness) run(ctx context.Context) {
	defer m.running.Store(false)
	m.reads.run(ctx)
}

func (f *memberForward) activeReadiness() *memberReadiness {
	if f == nil {
		return nil
	}
	if live := f.liveReadiness.Load(); live != nil {
		return live
	}
	return f.readiness
}

func (f *memberForward) activeEntryProof() *accessaddress.ProofResponder {
	if f == nil {
		return nil
	}
	if ep := f.liveEntryProof.Load(); ep != nil {
		return ep
	}
	return f.entryProof
}

// serveReadiness answers readyz on a member: 503 no_known_leader while its
// database node has lost the majority or known no leader for longer than
// the hold, then the route and clock verdicts, then the background business
// read. next answers a member that has no readiness of its own.
func (f *memberForward) serveReadiness(w http.ResponseWriter, r *http.Request, next http.Handler) {
	if f.standbyFenced != nil && f.standbyFenced() {
		api.WriteStandbyFenced(w)
		return
	}
	m := f.activeReadiness()
	if m.refuseWithoutNodeLeader(w, r, f.refusals) || m.refuseWhileCatchingUp(w, r, f) || f.refuseUnreachableLeader(w, r) || f.refuseClockSkew(w, r) {
		return
	}
	if m == nil || m.reads == nil {
		next.ServeHTTP(w, r)
		return
	}
	switch m.readsVerdict() {
	case businessReadsLate:
		f.refusals.refuse(w, r, refusalRequestDeadline)
	case businessReadsFailed:
		api.WriteReadiness(w, false)
	default:
		api.WriteReadiness(w, true)
	}
}

// readsVerdict is the background reader's verdict as readyz reads it. A
// reader that is not running, one not yet started or one whose context has
// ended, is failed whatever its last verdict: readyz never reads for itself
// on a member, so it cannot wait past S.
func (m *memberReadiness) readsVerdict() businessReadsVerdict {
	if !m.running.Load() {
		return businessReadsFailed
	}
	return m.reads.state()
}

// readinessVerdict returns whether this member's forward path and background
// business read are ready, and the refusal code when not ready. Both readyz
// and GET /api/v1/entry-proof use this verdict (ADR 0153 decision 4).
func (f *memberForward) readinessVerdict() (bool, string) {
	if f == nil {
		return true, ""
	}
	if f.standbyFenced != nil && f.standbyFenced() {
		return false, proto.RefusalStandbyFenced
	}
	m := f.activeReadiness()
	if m.nodeLost() {
		return false, refusalNoKnownLeader
	}
	if m.nodeCatchingUp() {
		return false, refusalDatabaseCatchingUp
	}
	if f.routeDown() {
		return false, refusalLeaderUnreachable
	}
	if f.closedClock() != nil {
		return false, refusalClockSkew
	}
	if m == nil || m.reads == nil {
		return true, ""
	}
	switch m.readsVerdict() {
	case businessReadsLate:
		return false, refusalRequestDeadline
	case businessReadsFailed:
		return false, refusalBusinessReadsUnavailable
	default:
		return true, ""
	}
}

// readsReady reports whether the member's answers may say ready on the
// background read: true where the member has no reader, as readyz answers
// without one (GWKS-674, ADR 0109 decision 3).
func (f *memberForward) readsReady() bool {
	m := f.activeReadiness()
	if m == nil || m.reads == nil {
		return true
	}
	return m.readsVerdict() == businessReadsReady
}

// readinessNodeLost is nodeLost of the forward's readiness; a nil forward
// has none.
func (f *memberForward) readinessNodeLost() bool {
	return f.activeReadiness().nodeLost()
}

func (f *memberForward) readinessNodeCatchingUp() bool {
	return f.activeReadiness().nodeCatchingUp()
}

// nodeLost reports whether readyz answers no_known_leader now for this
// member's database node; the member's own answers read it too, so they do
// not say ready while readyz refuses (GWKS-674). Nil has no verdict.
func (m *memberReadiness) nodeLost() bool {
	if m == nil || m.node == nil {
		return false
	}
	return m.node().Lost(m.now(), m.hold)
}

func (m *memberReadiness) nodeCatchingUp() bool {
	if m == nil || m.node == nil {
		return false
	}
	return m.node().CatchingUp()
}

func (m *memberReadiness) refuseWhileCatchingUp(w http.ResponseWriter, r *http.Request, f *memberForward) bool {
	if m == nil || m.node == nil {
		return false
	}
	node := m.node()
	catchingUp := node.CatchingUp()
	if m.catchingUp.Swap(catchingUp) != catchingUp && m.log != nil {
		if catchingUp {
			m.log.Warn("this member's database node is catching up; readyz answers database_catching_up",
				"last_error", node.CatchUpError)
		} else {
			m.log.Info("this member's database node has caught up; readyz no longer answers database_catching_up")
		}
	}
	if !catchingUp {
		return false
	}
	f.refusePublic(w, r, refusalDatabaseCatchingUp)
	return true
}

func (m *memberReadiness) refuseWithoutNodeLeader(w http.ResponseWriter, r *http.Request, refusals *businessRefusals) bool {
	if m == nil || m.node == nil {
		return false
	}
	now := m.now()
	node := m.node()
	lost := node.Lost(now, m.hold)
	if m.lost.Swap(lost) != lost && m.log != nil {
		if lost {
			m.log.Warn("this member's database node knows no leader; readyz answers no_known_leader",
				"no_majority_contact", node.NoMajority, "without_leader_ms", now.Sub(node.Since).Milliseconds(), "hold_ms", m.hold.Milliseconds())
		} else {
			m.log.Info("this member's database node knows a leader again; readyz no longer answers no_known_leader")
		}
	}
	if !lost {
		return false
	}
	refusals.refuse(w, r, refusalNoKnownLeader)
	return true
}
