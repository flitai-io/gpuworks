//go:build linux && dqlite

package cluster

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/canonical/go-dqlite/v3/client"
)

// Slow progress questions run in their own goroutine and never delay the
// 500 ms leader query in queryNodeLeader (ADR 0109 decision 20).
func TestSlowProgressQuestionsDoNotDelayLeaderQuery(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	leadership := newNodeLeadership(time.Now())
	self := client.NodeInfo{ID: 2, Address: "127.0.0.1:9002", Role: client.Voter}

	var leaderDialCount atomic.Int32
	leaderDial := func(callCtx context.Context, _ string) (net.Conn, error) {
		leaderDialCount.Add(1)
		return nil, context.DeadlineExceeded
	}

	progressStarted := make(chan struct{})
	releaseProgress := make(chan struct{})
	var progressCount atomic.Int32
	slowAsk := func(callCtx context.Context, _ string, _ uint64) (RaftProgress, error) {
		if progressCount.Add(1) == 1 {
			close(progressStarted)
			select {
			case <-releaseProgress:
			case <-callCtx.Done():
				return RaftProgress{}, callCtx.Err()
			}
		}
		return RaftProgress{ID: 2, State: RaftStateLeader, Term: 1, Leader: 2, Commit: 5, Stored: 5, Applied: 5}, nil
	}

	leaderDone := make(chan struct{})
	go func() {
		defer close(leaderDone)
		queryNodeLeader(ctx, self, leaderDial, leadership)
	}()
	catchUpDone := make(chan struct{})
	go func() {
		defer close(catchUpDone)
		runNodeCatchUp(ctx, self, leadership, slowAsk, nil, 20*time.Millisecond, time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()

	// Progress question is now blocked.
	<-progressStarted

	// While progress is blocked, queryNodeLeader must keep running on its
	// 500 ms cadence (at least 2 rounds within 1.4 s).
	deadline := time.Now().Add(1800 * time.Millisecond)
	for leaderDialCount.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if got := leaderDialCount.Load(); got < 2 {
		t.Fatalf("queryNodeLeader ran only %d times while progress was blocked, want >= 2", got)
	}
	if leadership.state().CaughtUp {
		t.Fatal("leadership marked caught up while first progress question was still blocked")
	}

	// Releasing progress lets catch-up finish and exit its goroutine cleanly.
	close(releaseProgress)
	select {
	case <-catchUpDone:
	case <-time.After(2 * time.Second):
		t.Fatal("runNodeCatchUp did not exit after catching up")
	}
	if !leadership.state().CaughtUp {
		t.Fatal("leadership not marked caught up after progress succeeded")
	}

	cancel()
	select {
	case <-leaderDone:
	case <-time.After(2 * time.Second):
		t.Fatal("queryNodeLeader did not exit on cancel")
	}
}

func TestRunNodeCatchUpStopsPromptlyOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	leadership := newNodeLeadership(time.Now())
	self := client.NodeInfo{ID: 1, Address: "127.0.0.1:9001", Role: client.Voter}
	entered := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		runNodeCatchUp(ctx, self, leadership, func(callCtx context.Context, _ string, _ uint64) (RaftProgress, error) {
			select {
			case <-entered:
			default:
				close(entered)
			}
			<-callCtx.Done()
			return RaftProgress{}, callCtx.Err()
		}, nil, catchUpQueryInterval, time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	<-entered
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runNodeCatchUp did not exit promptly on cancel")
	}
}
