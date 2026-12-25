package cluster

import (
	"errors"
	"fmt"
	"time"
)

const (
	// catchUpQueryInterval is how often a database process checks its own Raft
	// progress until it has caught up after starting (ADR 0109 decision 20).
	catchUpQueryInterval = 500 * time.Millisecond
	// catchUpLeaderFallback is how long a follower waits without obtaining a
	// target from its leader before falling back to the local catch-up rule.
	// Counted from the first attempt while without a target and not reset by a
	// leader change, so it finishes well inside an upgrade's 30 s Relook.
	catchUpLeaderFallback = 10 * time.Second
	// nodeFailureUnsupportedFormat is DQLITE_PARSE (1005), returned by a
	// database process that predates CLUSTER format 3 (Raft progress).
	nodeFailureUnsupportedFormat = 1005
)

// catchUpStep is the action or log event produced by one step of nodeCatchUp.
type catchUpStep struct {
	// AskLeader is nonzero when the rule needs the leader's Raft progress to
	// establish a target for the member's current term.
	AskLeader uint64
	// Warn is non-empty when the member's own node returned an unusable answer
	// and the caller should log a warning.
	Warn string
	// FallbackLog is non-empty when the rule switched to the local rule (leader
	// refused with 1005, or 10 s passed without a target) and the caller should
	// log it.
	FallbackLog string
}

// nodeCatchUp is the pure, one-time catch-up state machine for one database
// process (ADR 0109 decision 20). It starts unmet and, once met, stays met for
// the life of that process. It performs no I/O and holds no locks; callers
// serialize calls to its methods.
type nodeCatchUp struct {
	selfID uint64

	caughtUp bool
	lastErr  string

	// haveFirstStored and firstStored record Stored from the member's own first
	// usable non-unavailable progress answer, for the local rule.
	haveFirstStored bool
	firstStored     uint64

	// Target obtained from the leader (or from self when leading), bound to
	// the leader ID and Raft term it came from.
	hasTarget    bool
	targetLeader uint64
	targetTerm   uint64
	targetIndex  uint64

	// Local-rule fallback state.
	useLocalRule  bool
	noTargetSince time.Time

	// lastOwn holds the current round's valid own progress answer for use by
	// ObserveLeader in the same round.
	lastOwn RaftProgress
}

func newNodeCatchUp(selfID uint64) *nodeCatchUp {
	return &nodeCatchUp{selfID: selfID}
}

func (c *nodeCatchUp) CaughtUp() bool   { return c.caughtUp }
func (c *nodeCatchUp) LastError() string { return c.lastErr }

// ObserveNonVoter marks the condition met immediately: spares receive no Raft
// log and would never catch up otherwise; Raft brings a spare up to date before
// promoting it to a voter.
func (c *nodeCatchUp) ObserveNonVoter() {
	c.caughtUp = true
	c.lastErr = ""
}

// ObserveOwn applies one progress answer (or error) from this member's own
// database node at now. When the returned step has AskLeader != 0, the caller
// should query that leader's Raft progress and pass the result to ObserveLeader.
func (c *nodeCatchUp) ObserveOwn(now time.Time, own RaftProgress, err error) catchUpStep {
	if c.caughtUp {
		return catchUpStep{}
	}
	if err != nil {
		if isUnsupportedFormatFailure(err) {
			c.caughtUp = true
			c.lastErr = ""
			return catchUpStep{}
		}
		c.lastErr = err.Error()
		var u *RaftProgressUnusable
		if errors.As(err, &u) {
			return catchUpStep{Warn: err.Error()}
		}
		return catchUpStep{}
	}
	if own.ID != c.selfID {
		msg := fmt.Sprintf("unusable raft progress answer: answered by node %d, not %d", own.ID, c.selfID)
		c.lastErr = msg
		return catchUpStep{Warn: msg}
	}
	if own.Applied > own.Commit {
		msg := fmt.Sprintf("unusable raft progress answer: applied %d beyond its commit index %d", own.Applied, own.Commit)
		c.lastErr = msg
		return catchUpStep{Warn: msg}
	}
	if !c.haveFirstStored && own.State != RaftStateUnavailable {
		c.haveFirstStored = true
		c.firstStored = own.Stored
	}
	c.lastOwn = own

	selfLeads := own.State == RaftStateLeader && own.Leader == c.selfID
	followsOther := own.State == RaftStateFollower && own.Leader != 0 && own.Leader != c.selfID
	if !selfLeads && !followsOther {
		c.clearTarget()
		c.lastErr = ""
		return catchUpStep{}
	}
	if c.useLocalRule {
		c.evalLocalRule(own)
		return catchUpStep{}
	}
	if c.hasTarget && (c.targetLeader != own.Leader || c.targetTerm != own.Term) {
		c.clearTarget()
	}
	if selfLeads {
		if !c.hasTarget {
			c.hasTarget = true
			c.targetLeader = c.selfID
			c.targetTerm = own.Term
			c.targetIndex = own.Stored
			c.noTargetSince = time.Time{}
		}
		c.lastErr = ""
		if own.Applied >= c.targetIndex {
			c.caughtUp = true
		}
		return catchUpStep{}
	}
	// Following another member.
	if c.hasTarget {
		c.lastErr = ""
		if own.Applied >= c.targetIndex {
			c.caughtUp = true
		}
		return catchUpStep{}
	}
	if c.noTargetSince.IsZero() {
		c.noTargetSince = now
	}
	return catchUpStep{AskLeader: own.Leader}
}

// ObserveLeader applies the leader's Raft progress answer (or error) requested
// by the preceding ObserveOwn call in the same round.
func (c *nodeCatchUp) ObserveLeader(now time.Time, leaderID uint64, leader RaftProgress, err error) catchUpStep {
	if c.caughtUp || leaderID == 0 || leaderID != c.lastOwn.Leader {
		return catchUpStep{}
	}
	if err != nil {
		if isUnsupportedFormatFailure(err) {
			c.useLocalRule = true
			c.clearTarget()
			c.lastErr = ""
			c.evalLocalRule(c.lastOwn)
			return catchUpStep{
				FallbackLog: fmt.Sprintf("leader %d refused raft progress with code %d; falling back to local catch-up rule",
					leaderID, nodeFailureUnsupportedFormat),
			}
		}
		c.lastErr = err.Error()
		return c.maybeFallbackLocal(now, leaderID, err.Error())
	}
	if leader.ID != leaderID {
		msg := fmt.Sprintf("unusable leader raft progress answer: answered by node %d, not %d", leader.ID, leaderID)
		c.lastErr = msg
		return c.maybeFallbackLocal(now, leaderID, msg)
	}
	if leader.Applied > leader.Commit {
		msg := fmt.Sprintf("unusable leader raft progress answer: applied %d beyond its commit index %d", leader.Applied, leader.Commit)
		c.lastErr = msg
		return c.maybeFallbackLocal(now, leaderID, msg)
	}
	if leader.State != RaftStateLeader || leader.Term != c.lastOwn.Term {
		msg := fmt.Sprintf("node %d answered state=%s term=%d, not leader in term %d", leaderID, leader.State, leader.Term, c.lastOwn.Term)
		c.lastErr = msg
		return c.maybeFallbackLocal(now, leaderID, msg)
	}
	c.hasTarget = true
	c.targetLeader = leaderID
	c.targetTerm = c.lastOwn.Term
	c.targetIndex = leader.Stored
	c.noTargetSince = time.Time{}
	c.lastErr = ""
	if c.lastOwn.Applied >= c.targetIndex {
		c.caughtUp = true
	}
	return catchUpStep{}
}

func (c *nodeCatchUp) clearTarget() {
	c.hasTarget = false
	c.targetLeader = 0
	c.targetTerm = 0
	c.targetIndex = 0
}

func (c *nodeCatchUp) evalLocalRule(own RaftProgress) {
	if !c.haveFirstStored {
		return
	}
	if own.Applied >= min(c.firstStored, own.Stored) {
		c.caughtUp = true
		c.lastErr = ""
	}
}

func (c *nodeCatchUp) maybeFallbackLocal(now time.Time, leaderID uint64, reason string) catchUpStep {
	if c.noTargetSince.IsZero() {
		c.noTargetSince = now
	}
	elapsed := now.Sub(c.noTargetSince)
	if elapsed < catchUpLeaderFallback {
		return catchUpStep{}
	}
	c.useLocalRule = true
	c.clearTarget()
	c.evalLocalRule(c.lastOwn)
	if c.caughtUp {
		c.lastErr = ""
	}
	return catchUpStep{
		FallbackLog: fmt.Sprintf("no usable raft progress target from leader after %s (leader %d: %s); falling back to local catch-up rule",
			elapsed.Round(time.Millisecond), leaderID, reason),
	}
}

func isUnsupportedFormatFailure(err error) bool {
	var failure *NodeFailure
	return errors.As(err, &failure) && failure.Code == nodeFailureUnsupportedFormat
}
