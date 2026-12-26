package cluster

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNodeCatchUpUncommittedLeaderDoesNotMeetCondition(t *testing.T) {
	base := time.Unix(1700000000, 0)

	t.Run("leader itself with commit=1 stored=902 applied=1", func(t *testing.T) {
		c := newNodeCatchUp(1)
		step := c.ObserveOwn(base, RaftProgress{
			ID: 1, State: RaftStateLeader, Term: 5, Leader: 1,
			Commit: 1, Stored: 902, Applied: 1,
		}, nil)
		if step.AskLeader != 0 || c.CaughtUp() {
			t.Fatalf("uncommitted leader: step=%+v caughtUp=%t, want not caught up", step, c.CaughtUp())
		}
		// Partial replay does not meet target 902.
		step = c.ObserveOwn(base.Add(500*time.Millisecond), RaftProgress{
			ID: 1, State: RaftStateLeader, Term: 5, Leader: 1,
			Commit: 903, Stored: 905, Applied: 901,
		}, nil)
		if step.AskLeader != 0 || c.CaughtUp() {
			t.Fatalf("partial replay: step=%+v caughtUp=%t, want not caught up", step, c.CaughtUp())
		}
		// Reaching the original target 902 under the same term meets the condition
		// even if new entries pushed Stored further ahead.
		step = c.ObserveOwn(base.Add(time.Second), RaftProgress{
			ID: 1, State: RaftStateLeader, Term: 5, Leader: 1,
			Commit: 906, Stored: 910, Applied: 902,
		}, nil)
		if step.AskLeader != 0 || !c.CaughtUp() {
			t.Fatalf("at target 902: step=%+v caughtUp=%t, want caught up", step, c.CaughtUp())
		}
		// Once met, stays met for the life of the process.
		step = c.ObserveOwn(base.Add(2*time.Second), RaftProgress{}, context.DeadlineExceeded)
		if step.AskLeader != 0 || !c.CaughtUp() || c.LastError() != "" {
			t.Fatalf("after caught up: step=%+v caughtUp=%t err=%q", step, c.CaughtUp(), c.LastError())
		}
	})

	t.Run("follower asking uncommitted leader with commit=1 stored=902 applied=1", func(t *testing.T) {
		c := newNodeCatchUp(2)
		step := c.ObserveOwn(base, RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 5, Leader: 1,
			Commit: 1, Stored: 902, Applied: 1,
		}, nil)
		if step.AskLeader != 1 || c.CaughtUp() {
			t.Fatalf("follower own step=%+v caughtUp=%t, want AskLeader=1", step, c.CaughtUp())
		}
		// Target must come from leader.Stored (902), never leader.Commit (1).
		step = c.ObserveLeader(base.Add(50*time.Millisecond), 1, RaftProgress{
			ID: 1, State: RaftStateLeader, Term: 5, Leader: 1,
			Commit: 1, Stored: 902, Applied: 1,
		}, nil)
		if step.FallbackLog != "" || c.CaughtUp() {
			t.Fatalf("follower after leader answer: step=%+v caughtUp=%t, want not caught up", step, c.CaughtUp())
		}
		// Still below 902 does not re-ask the leader and stays unmet.
		step = c.ObserveOwn(base.Add(500*time.Millisecond), RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 5, Leader: 1,
			Commit: 500, Stored: 902, Applied: 500,
		}, nil)
		if step.AskLeader != 0 || c.CaughtUp() {
			t.Fatalf("follower at 500: step=%+v caughtUp=%t, want cached target and unmet", step, c.CaughtUp())
		}
		// Reaching 902 meets the condition.
		step = c.ObserveOwn(base.Add(time.Second), RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 5, Leader: 1,
			Commit: 903, Stored: 903, Applied: 902,
		}, nil)
		if step.AskLeader != 0 || !c.CaughtUp() {
			t.Fatalf("follower at 902: step=%+v caughtUp=%t, want caught up", step, c.CaughtUp())
		}
	})
}

func TestNodeCatchUpTargetBoundToLeaderAndTerm(t *testing.T) {
	base := time.Unix(1700000000, 0)
	c := newNodeCatchUp(2)

	// Follower sees leader 1 in term 4.
	step := c.ObserveOwn(base, RaftProgress{
		ID: 2, State: RaftStateFollower, Term: 4, Leader: 1,
		Commit: 100, Stored: 100, Applied: 100,
	}, nil)
	if step.AskLeader != 1 {
		t.Fatalf("step=%+v, want AskLeader=1", step)
	}
	// Node 1 answers as follower (no longer leader) -> ignored.
	step = c.ObserveLeader(base.Add(10*time.Millisecond), 1, RaftProgress{
		ID: 1, State: RaftStateFollower, Term: 4, Leader: 3,
		Commit: 50, Stored: 50, Applied: 50,
	}, nil)
	if c.CaughtUp() || step.FallbackLog != "" || c.LastError() == "" {
		t.Fatalf("non-leader answer: step=%+v caughtUp=%t err=%q", step, c.CaughtUp(), c.LastError())
	}

	// Next round asks leader 1 again; leader 1 answers in another term (5) -> ignored.
	step = c.ObserveOwn(base.Add(500*time.Millisecond), RaftProgress{
		ID: 2, State: RaftStateFollower, Term: 4, Leader: 1,
		Commit: 100, Stored: 100, Applied: 100,
	}, nil)
	if step.AskLeader != 1 {
		t.Fatalf("re-ask after non-leader: step=%+v, want AskLeader=1", step)
	}
	step = c.ObserveLeader(base.Add(510*time.Millisecond), 1, RaftProgress{
		ID: 1, State: RaftStateLeader, Term: 5, Leader: 1,
		Commit: 50, Stored: 50, Applied: 50,
	}, nil)
	if c.CaughtUp() || c.LastError() == "" {
		t.Fatalf("wrong-term answer must be ignored: caughtUp=%t err=%q", c.CaughtUp(), c.LastError())
	}

	// Leader 1 answers cleanly in term 4 with stored=200 -> target=200.
	step = c.ObserveOwn(base.Add(time.Second), RaftProgress{
		ID: 2, State: RaftStateFollower, Term: 4, Leader: 1,
		Commit: 100, Stored: 100, Applied: 100,
	}, nil)
	if step.AskLeader != 1 {
		t.Fatalf("step=%+v, want AskLeader=1", step)
	}
	c.ObserveLeader(base.Add(1010*time.Millisecond), 1, RaftProgress{
		ID: 1, State: RaftStateLeader, Term: 4, Leader: 1,
		Commit: 200, Stored: 200, Applied: 200,
	}, nil)
	if c.CaughtUp() {
		t.Fatal("caught up at applied=100 with target=200")
	}

	// Term changes to 5 with same leader 1 -> target 200 must be dropped and re-asked.
	step = c.ObserveOwn(base.Add(1500*time.Millisecond), RaftProgress{
		ID: 2, State: RaftStateFollower, Term: 5, Leader: 1,
		Commit: 200, Stored: 200, Applied: 200,
	}, nil)
	if step.AskLeader != 1 || c.CaughtUp() {
		t.Fatalf("term change must drop target and re-ask: step=%+v caughtUp=%t", step, c.CaughtUp())
	}
	// Leader 1 in term 5 has stored=250.
	c.ObserveLeader(base.Add(1510*time.Millisecond), 1, RaftProgress{
		ID: 1, State: RaftStateLeader, Term: 5, Leader: 1,
		Commit: 250, Stored: 250, Applied: 250,
	}, nil)
	if c.CaughtUp() {
		t.Fatal("caught up at applied=200 with target=250")
	}

	// Leader changes to 3 in term 6 -> target 250 must be dropped and re-asked.
	step = c.ObserveOwn(base.Add(2*time.Second), RaftProgress{
		ID: 2, State: RaftStateFollower, Term: 6, Leader: 3,
		Commit: 250, Stored: 250, Applied: 250,
	}, nil)
	if step.AskLeader != 3 || c.CaughtUp() {
		t.Fatalf("leader change must drop target and re-ask 3: step=%+v caughtUp=%t", step, c.CaughtUp())
	}
	// Leader 3 answers stored=300; follower is far behind at 250, then catches up to 300.
	c.ObserveLeader(base.Add(2010*time.Millisecond), 3, RaftProgress{
		ID: 3, State: RaftStateLeader, Term: 6, Leader: 3,
		Commit: 300, Stored: 300, Applied: 300,
	}, nil)
	if c.CaughtUp() {
		t.Fatal("caught up at applied=250 with target=300")
	}
	step = c.ObserveOwn(base.Add(2500*time.Millisecond), RaftProgress{
		ID: 2, State: RaftStateFollower, Term: 6, Leader: 3,
		Commit: 300, Stored: 300, Applied: 300,
	}, nil)
	if step.AskLeader != 0 || !c.CaughtUp() {
		t.Fatalf("at leader 3 target 300: step=%+v caughtUp=%t", step, c.CaughtUp())
	}
}

func TestNodeCatchUpNoUsableAnswerTable(t *testing.T) {
	base := time.Unix(1700000000, 0)
	err1005 := &NodeFailure{Question: "raft progress", Code: 1005, Message: "unrecognized cluster format"}

	t.Run("own node refused with 1005 is met immediately", func(t *testing.T) {
		c := newNodeCatchUp(1)
		step := c.ObserveOwn(base, RaftProgress{}, err1005)
		if !c.CaughtUp() || step != (catchUpStep{}) || c.LastError() != "" {
			t.Fatalf("own 1005: caughtUp=%t step=%+v err=%q", c.CaughtUp(), step, c.LastError())
		}
	})

	t.Run("own node timeout or conn error is not met and keeps last error", func(t *testing.T) {
		c := newNodeCatchUp(1)
		for i, err := range []error{context.DeadlineExceeded, errors.New("connection refused")} {
			step := c.ObserveOwn(base.Add(time.Duration(i)*6*time.Second), RaftProgress{}, err)
			if c.CaughtUp() || step != (catchUpStep{}) || !strings.Contains(c.LastError(), err.Error()) {
				t.Fatalf("own error %d (%v): caughtUp=%t step=%+v err=%q", i, err, c.CaughtUp(), step, c.LastError())
			}
		}
		// Own node timeouts for > 10 s must not trigger the leader fallback.
		step := c.ObserveOwn(base.Add(15*time.Second), RaftProgress{
			ID: 1, State: RaftStateFollower, Term: 2, Leader: 2,
			Commit: 10, Stored: 10, Applied: 10,
		}, nil)
		if c.CaughtUp() || step.AskLeader != 2 {
			t.Fatalf("after own timeouts must still ask leader: caughtUp=%t step=%+v", c.CaughtUp(), step)
		}
	})

	t.Run("own node unusable answer warns and retries", func(t *testing.T) {
		c := newNodeCatchUp(1)
		cases := []struct {
			name string
			own  RaftProgress
			err  error
		}{
			{"decoder unusable", RaftProgress{}, &RaftProgressUnusable{Detail: "version 2"}},
			{"another node id", RaftProgress{ID: 99, State: RaftStateFollower, Commit: 5, Stored: 5, Applied: 5}, nil},
			{"applied beyond commit", RaftProgress{ID: 1, State: RaftStateFollower, Commit: 5, Stored: 10, Applied: 6}, nil},
		}
		for _, tc := range cases {
			step := c.ObserveOwn(base, tc.own, tc.err)
			if c.CaughtUp() || step.AskLeader != 0 || step.Warn == "" || c.LastError() == "" {
				t.Fatalf("%s: caughtUp=%t step=%+v err=%q", tc.name, c.CaughtUp(), step, c.LastError())
			}
		}
	})

	t.Run("leader refused with 1005 uses local rule at once", func(t *testing.T) {
		c := newNodeCatchUp(2)
		step := c.ObserveOwn(base, RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 3, Leader: 1,
			Commit: 10, Stored: 900, Applied: 10,
		}, nil)
		if step.AskLeader != 1 {
			t.Fatalf("step=%+v", step)
		}
		step = c.ObserveLeader(base.Add(10*time.Millisecond), 1, RaftProgress{}, err1005)
		if c.CaughtUp() || step.FallbackLog == "" {
			t.Fatalf("leader 1005 with applied<stored: caughtUp=%t step=%+v", c.CaughtUp(), step)
		}
		// While no leader is followed, local rule does not trigger even if applied==stored.
		step = c.ObserveOwn(base.Add(500*time.Millisecond), RaftProgress{
			ID: 2, State: RaftStateCandidate, Term: 4, Leader: 0,
			Commit: 900, Stored: 900, Applied: 900,
		}, nil)
		if c.CaughtUp() {
			t.Fatal("local rule must require following a leader or leading")
		}
		// Once following a leader with applied >= min(firstStored, storedNow), met.
		step = c.ObserveOwn(base.Add(time.Second), RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 4, Leader: 1,
			Commit: 900, Stored: 900, Applied: 900,
		}, nil)
		if !c.CaughtUp() || step.AskLeader != 0 {
			t.Fatalf("local rule satisfied: caughtUp=%t step=%+v", c.CaughtUp(), step)
		}
	})

	t.Run("cut-off uncommitted tail meets local rule via min(firstStored, storedNow)", func(t *testing.T) {
		c := newNodeCatchUp(2)
		// First answer has uncommitted tail up to 910.
		step := c.ObserveOwn(base, RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 3, Leader: 1,
			Commit: 1, Stored: 910, Applied: 1,
		}, nil)
		if step.AskLeader != 1 {
			t.Fatalf("step=%+v", step)
		}
		c.ObserveLeader(base.Add(10*time.Millisecond), 1, RaftProgress{}, err1005)
		// Leader truncated the 10 uncommitted entries; storedNow is 900.
		// Applied=899 is still below min(910, 900)=900.
		c.ObserveOwn(base.Add(500*time.Millisecond), RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 3, Leader: 1,
			Commit: 900, Stored: 900, Applied: 899,
		}, nil)
		if c.CaughtUp() {
			t.Fatal("caught up before reaching truncated stored=900")
		}
		// Applied=900 reaches min(910, 900)=900 -> caught up!
		c.ObserveOwn(base.Add(time.Second), RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 3, Leader: 1,
			Commit: 900, Stored: 900, Applied: 900,
		}, nil)
		if !c.CaughtUp() {
			t.Fatal("cut-off tail should satisfy local rule at applied=min(910, 900)=900")
		}
	})

	t.Run("10 s fallback under slow leader queries and leader changes", func(t *testing.T) {
		c := newNodeCatchUp(2)
		// Round 1 at t=0: asks leader 1, slow timeout finishes at t=5s.
		step := c.ObserveOwn(base, RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 3, Leader: 1,
			Commit: 500, Stored: 500, Applied: 500,
		}, nil)
		if step.AskLeader != 1 {
			t.Fatalf("round 1 step=%+v", step)
		}
		step = c.ObserveLeader(base.Add(5*time.Second), 1, RaftProgress{}, context.DeadlineExceeded)
		if c.CaughtUp() || step.FallbackLog != "" || !strings.Contains(c.LastError(), context.DeadlineExceeded.Error()) {
			t.Fatalf("after 5s timeout: caughtUp=%t step=%+v err=%q", c.CaughtUp(), step, c.LastError())
		}
		// Round 2 at t=5.5s: leader changed to 3 in term 4 (must NOT reset the 10s clock!).
		// Slow unusable answer arrives at t=9.5s (< 10s).
		step = c.ObserveOwn(base.Add(5500*time.Millisecond), RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 4, Leader: 3,
			Commit: 500, Stored: 500, Applied: 500,
		}, nil)
		if step.AskLeader != 3 {
			t.Fatalf("round 2 step=%+v", step)
		}
		step = c.ObserveLeader(base.Add(9500*time.Millisecond), 3, RaftProgress{}, &RaftProgressUnusable{Detail: "version 2"})
		if c.CaughtUp() || step.FallbackLog != "" {
			t.Fatalf("at 9.5s should not fall back yet: caughtUp=%t step=%+v", c.CaughtUp(), step)
		}
		// Round 3 at t=10s: leader 3 answers wrong term at t=10.1s (>= 10s from t=0!) -> fallback!
		step = c.ObserveOwn(base.Add(10*time.Second), RaftProgress{
			ID: 2, State: RaftStateFollower, Term: 4, Leader: 3,
			Commit: 500, Stored: 500, Applied: 500,
		}, nil)
		if step.AskLeader != 3 {
			t.Fatalf("round 3 step=%+v", step)
		}
		step = c.ObserveLeader(base.Add(10100*time.Millisecond), 3, RaftProgress{
			ID: 3, State: RaftStateFollower, Term: 5, Leader: 1,
			Commit: 500, Stored: 500, Applied: 500,
		}, nil)
		if step.FallbackLog == "" || !c.CaughtUp() || c.LastError() != "" {
			t.Fatalf("at 10.1s expected fallback and caughtUp: step=%+v caughtUp=%t err=%q", step, c.CaughtUp(), c.LastError())
		}
	})

	t.Run("non-voter is met immediately", func(t *testing.T) {
		c := newNodeCatchUp(4)
		c.ObserveNonVoter()
		if !c.CaughtUp() {
			t.Fatal("non-voter must be caught up immediately")
		}
	})
}

func TestNodeLeaderCatchingUpHelper(t *testing.T) {
	if !(NodeLeader{Known: true}).CatchingUp() {
		t.Fatal("voter with CaughtUp=false should be CatchingUp")
	}
	if (NodeLeader{Known: true, CaughtUp: true}).CatchingUp() {
		t.Fatal("voter with CaughtUp=true should not be CatchingUp")
	}
	if (NodeLeader{NonVoter: true}).CatchingUp() {
		t.Fatal("non-voter should never be CatchingUp")
	}
	// Answering non-voter on nodeLeadership latches CaughtUp even if promoted later.
	l := newNodeLeadership(start)
	l.answeredLeader(ms(100), 0, "", false, true)
	if got := l.state(); !got.CaughtUp || got.CatchingUp() {
		t.Fatalf("non-voter state = %+v, want CaughtUp=true", got)
	}
	l.answeredLeader(ms(200), 1, "a", true, true)
	if got := l.state(); !got.CaughtUp || got.CatchingUp() {
		t.Fatalf("promoted spare state = %+v, want CaughtUp latched true", got)
	}
}
