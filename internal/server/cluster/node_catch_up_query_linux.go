//go:build linux && dqlite

package cluster

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/canonical/go-dqlite/v3/client"
)

// catchUpQueryInterval is how often a database process checks its own Raft
// progress until it has caught up after starting (ADR 0109 decision 20).
const catchUpQueryInterval = 500 * time.Millisecond

type (
	raftProgressAskFunc   func(ctx context.Context, address string, id uint64) (RaftProgress, error)
	catchUpLeaderAddrFunc func(ctx context.Context, leaderID uint64) (string, error)
)

// noteCatchUp records the one-way startup catch-up verdict and last error.
// Once caughtUp becomes true, it stays true for the life of the process.
func (l *nodeLeadership) noteCatchUp(caughtUp bool, lastErr string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if caughtUp {
		l.caughtUp = true
		l.catchUpErr = ""
	} else if !l.caughtUp {
		l.catchUpErr = lastErr
	}
	l.mu.Unlock()
}

// queryNodeCatchUp asks this member's own database node (and, when following,
// its leader's database node) for Raft progress until the one-time catch-up
// condition is met (ADR 0109 decision 20). It runs in its own goroutine,
// started and stopped with the database process, so slow progress questions
// never delay the 500 ms leader query in queryNodeLeader.
func queryNodeCatchUp(
	ctx context.Context,
	self client.NodeInfo,
	members directoryMembers,
	localDial, dial client.DialFunc,
	leadership *nodeLeadership,
) {
	ask := func(callCtx context.Context, address string, id uint64) (RaftProgress, error) {
		d := func(dCtx context.Context, addr string) (net.Conn, error) {
			if id == self.ID {
				return localDial(dCtx, addr)
			}
			return dial(dCtx, addr)
		}
		return ReadRaftProgress(callCtx, address, id, d)
	}
	resolveLeader := func(callCtx context.Context, leaderID uint64) (string, error) {
		return resolveCatchUpLeaderAddress(callCtx, self, members, localDial, leadership, leaderID)
	}
	runNodeCatchUp(ctx, self, leadership, ask, resolveLeader, catchUpQueryInterval, time.Now, slog.Default())
}

func runNodeCatchUp(
	ctx context.Context,
	self client.NodeInfo,
	leadership *nodeLeadership,
	ask raftProgressAskFunc,
	resolveLeader catchUpLeaderAddrFunc,
	interval time.Duration,
	now func() time.Time,
	log *slog.Logger,
) {
	if leadership == nil {
		return
	}
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	state := newNodeCatchUp(self.ID)
	for {
		if ctx.Err() != nil {
			return
		}
		if cur := leadership.state(); cur.CaughtUp || cur.NonVoter {
			state.ObserveNonVoter()
			leadership.noteCatchUp(true, "")
			return
		}
		own, ownErr := ask(ctx, self.Address, self.ID)
		if ctx.Err() != nil {
			return
		}
		step := state.ObserveOwn(now(), own, ownErr)
		if step.Warn != "" {
			log.Warn("database catch-up received an unusable raft progress answer from own node",
				"member_id", self.ID, "address", self.Address, "err", step.Warn)
		}
		if step.AskLeader != 0 && !state.CaughtUp() {
			leaderAddr, addrErr := resolveLeader(ctx, step.AskLeader)
			var lp RaftProgress
			var lErr error
			if addrErr != nil {
				lErr = addrErr
			} else {
				lp, lErr = ask(ctx, leaderAddr, step.AskLeader)
			}
			if ctx.Err() != nil {
				return
			}
			step = state.ObserveLeader(now(), step.AskLeader, lp, lErr)
			if step.FallbackLog != "" {
				log.Warn("database catch-up switched to local rule",
					"member_id", self.ID, "detail", step.FallbackLog)
			}
		}
		leadership.noteCatchUp(state.CaughtUp(), state.LastError())
		if state.CaughtUp() {
			return
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func resolveCatchUpLeaderAddress(
	ctx context.Context,
	self client.NodeInfo,
	members directoryMembers,
	localDial client.DialFunc,
	leadership *nodeLeadership,
	leaderID uint64,
) (string, error) {
	if st := leadership.state(); st.LeaderID == leaderID && st.LeaderAddress != "" {
		return st.LeaderAddress, nil
	}
	if listed, err := members.Get(ctx); err == nil {
		for _, m := range listed {
			if m.ID == leaderID && m.Address != "" {
				return m.Address, nil
			}
		}
	}
	ask, cancel := context.WithTimeout(ctx, ClusterQuestionLimit)
	defer cancel()
	c, err := client.New(ask, self.Address, client.WithDialFunc(localDial))
	if err != nil {
		return "", err
	}
	defer c.Close()
	listed, err := c.Cluster(ask)
	if err != nil {
		return "", err
	}
	for _, m := range listed {
		if m.ID == leaderID && m.Address != "" {
			return m.Address, nil
		}
	}
	return "", fmt.Errorf("leader node %d address not found in cluster configuration", leaderID)
}
