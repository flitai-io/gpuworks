//go:build linux && dqlite

package app

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/cluster"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// An upgrade wait reaches the storage stall window (GWKS-790): each mark that
// markClusterUpgrade(true) or waitForClusterUpgrade makes is one call to
// cluster.StorageStallsAwaitUpgrade, and ending the upgrade makes none.
func TestClusterUpgradeMarksReachTheStallWindow(t *testing.T) {
	if reflect.ValueOf(markStorageStallsAwaiting).Pointer() != reflect.ValueOf(cluster.StorageStallsAwaitUpgrade).Pointer() {
		t.Fatal("the app's stall mark is not cluster.StorageStallsAwaitUpgrade")
	}
	calls := 0
	previous := markStorageStallsAwaiting
	markStorageStallsAwaiting = func() { calls++ }
	t.Cleanup(func() { markStorageStallsAwaiting = previous })
	a := &App{log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	a.markClusterUpgrade(true)
	if calls != 1 {
		t.Fatalf("an upgrade mark reached the stall window %d times, want 1", calls)
	}
	a.markClusterUpgrade(false)
	if calls != 1 {
		t.Fatalf("ending the upgrade reached the stall window: %d calls, want still 1", calls)
	}

	// The wait marks before it waits; a cancelled context ends the wait at once
	// with no member runtime or business gate to consult.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	announced := false
	if a.waitForClusterUpgrade(ctx, &announced) {
		t.Fatal("waitForClusterUpgrade returned true with a cancelled context")
	}
	if calls != 2 {
		t.Fatalf("waiting for the upgrade reached the stall window %d times in total, want 2", calls)
	}
}

type fakeUpgradeChangesSession struct {
	changes *cluster.LeaderChanges
}

func (f fakeUpgradeChangesSession) Close() error                                  { return nil }
func (f fakeUpgradeChangesSession) DatabaseLeaderChanges() *cluster.LeaderChanges { return f.changes }

// markClusterUpgrade propagates the awaiting-upgrade state to LeaderChanges
// both before store classification (via joinedRaft, during ErrSchemaUpgradePending)
// and after store classification (via Store.DatabaseHandoverNode).
func TestClusterUpgradeMarksPropagateToLeaderChanges(t *testing.T) {
	previous := markStorageStallsAwaiting
	markStorageStallsAwaiting = func() {}
	t.Cleanup(func() { markStorageStallsAwaiting = previous })

	now := time.Now().UnixNano()
	newChanges := func() *cluster.LeaderChanges {
		return cluster.NewLeaderChangesForTest(
			"at="+strconv.FormatInt(now, 10)+" event=state old=UNAVAILABLE new=FOLLOWER term=1 id=2 address=192.0.2.2:9443",
			"at="+strconv.FormatInt(now+1000, 10)+" event=following leader=1 leader_address=192.0.2.1:9443 term=5",
		)
	}
	takeover := func(c *cluster.LeaderChanges, term int64) {
		c.RecordForTest(
			"at="+strconv.FormatInt(now+term*10000, 10)+" event=election_start reason=transfer_requested term="+strconv.FormatInt(term-1, 10)+" from=1",
			"at="+strconv.FormatInt(now+term*10000+1000, 10)+" event=state old=CANDIDATE new=LEADER term="+strconv.FormatInt(term, 10)+" id=2 address=192.0.2.2:9443",
		)
	}
	verifyCleared := func(t *testing.T, c *cluster.LeaderChanges) {
		t.Helper()
		c.RecordForTest(
			"at="+strconv.FormatInt(now+70000, 10)+" event=state old=LEADER new=FOLLOWER term=7 id=2 address=192.0.2.2:9443",
			"at="+strconv.FormatInt(now+71000, 10)+" event=following leader=1 leader_address=192.0.2.1:9443 term=7",
		)
		takeover(c, 8)
		got, ok := c.Current()
		if !ok || got.Code != messages.LeaderChangeUnknown || !got.Notice() {
			t.Fatalf("after clearing upgrade mark: got %+v ok=%v, want %s notice=true", got, ok, messages.LeaderChangeUnknown)
		}
	}

	t.Run("before store classification via joinedRaft", func(t *testing.T) {
		changes := newChanges()
		a := &App{log: slog.New(slog.NewTextHandler(io.Discard, nil)), memberState: memberState{joinedRaft: fakeUpgradeChangesSession{changes: changes}}}
		a.markClusterUpgrade(true)
		takeover(changes, 6)
		a.markClusterUpgrade(false)
		got, ok := changes.Current()
		if !ok || got.Code != messages.LeaderChangeOnRequest || got.Notice() {
			t.Fatalf("got %+v ok=%v, want %s notice=false", got, ok, messages.LeaderChangeOnRequest)
		}
		verifyCleared(t, changes)
	})

	t.Run("after store classification via DatabaseHandoverNode", func(t *testing.T) {
		st, err := store.Open(memdb.DSN(t, "upgrade_leader_changes"), bus.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		changes := newChanges()
		st.SetDatabaseHandoverNode(cluster.HandoverNode{Self: 2, Changes: changes})
		a := &App{log: slog.New(slog.NewTextHandler(io.Discard, nil)), store: st}
		a.markClusterUpgrade(true)
		takeover(changes, 6)
		a.markClusterUpgrade(false)
		got, ok := changes.Current()
		if !ok || got.Code != messages.LeaderChangeOnRequest || got.Notice() {
			t.Fatalf("got %+v ok=%v, want %s notice=false", got, ok, messages.LeaderChangeOnRequest)
		}
		verifyCleared(t, changes)
	})

	t.Run("cross-classification handoff from joinedRaft to Store", func(t *testing.T) {
		st, err := store.Open(memdb.DSN(t, "upgrade_leader_changes_handoff"), bus.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		changes := newChanges()
		st.SetDatabaseHandoverNode(cluster.HandoverNode{Self: 2, Changes: changes})
		a := &App{log: slog.New(slog.NewTextHandler(io.Discard, nil)), memberState: memberState{joinedRaft: fakeUpgradeChangesSession{changes: changes}}}
		// Marked while awaiting schema upgrade before a.store is classified.
		a.markClusterUpgrade(true)
		takeover(changes, 6)
		// Classification completes and binds a.store to the same LeaderChanges.
		a.store = st
		a.markClusterUpgrade(false)
		got, ok := changes.Current()
		if !ok || got.Code != messages.LeaderChangeOnRequest || got.Notice() {
			t.Fatalf("got %+v ok=%v, want %s notice=false", got, ok, messages.LeaderChangeOnRequest)
		}
		verifyCleared(t, changes)
	})
}
