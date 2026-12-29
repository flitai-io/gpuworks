package cluster

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

// AnnounceStop waits for the initial stop note to be delivered before
// returning so the caller's teardown (forgetting confirmed membership and
// closing the member route) cannot race with delivery, while still bounding
// the wait to noteWait when a peer does not answer.
func TestAnnounceStopWaitsForDeliveryBeforeReturning(t *testing.T) {
	t.Run("waits for delivery before caller tears down", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := newChangeCluster(t)
			c.led()
			var tornDown atomic.Bool
			var delivered bool
			c.members[1].changes.TellThrough(func(_ context.Context, _ uint64, note []byte) error {
				time.Sleep(50 * time.Millisecond)
				if tornDown.Load() {
					return context.Canceled
				}
				delivered = true
				return c.members[2].changes.Noted(note)
			})
			c.members[1].changes.AnnounceStop()
			// Caller immediately tears down membership cache and member route
			// as runJoinedMaterialLifecycle does on cancel.
			tornDown.Store(true)
			if !delivered {
				t.Fatal("AnnounceStop returned before delivering the stop note")
			}
			c.transfer(1, 2, 5, 1000)
			c.want(2, messages.ErrorClusterLeadershipHandedOver, map[string]any{"from": "192.0.2.1", "to": "192.0.2.2"}, false)
		})
	})

	t.Run("bounded by noteWait when peer never answers", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := newChangeCluster(t)
			c.led()
			release := make(chan struct{})
			defer close(release)
			c.members[1].changes.TellThrough(func(context.Context, uint64, []byte) error {
				// Deliberately ignore ctx to verify AnnounceStop's own timer.
				<-release
				return context.DeadlineExceeded
			})
			began := time.Now()
			c.members[1].changes.AnnounceStop()
			if waited := time.Since(began); waited != noteWait {
				t.Fatalf("AnnounceStop waited %v, want %v", waited, noteWait)
			}
		})
	})
}

// A member whose business and member route are closed while waiting for a
// cluster upgrade (schema migration or upgrading phase) cannot receive a
// handover note over the member route, nor can stall or storage handovers
// target it. A transfer_requested election during that window is therefore
// the upgrade's handover, whereas silence from a crashed leader still raises
// CLUSTER_LEADER_SILENT, and normal serving after the upgrade never guesses.
func TestLeaderChangeDuringAwaitingUpgrade(t *testing.T) {
	want := map[string]any{"from": "192.0.2.1", "to": "192.0.2.2"}

	t.Run("transfer_requested without a note while awaiting upgrade", func(t *testing.T) {
		c := newChangeCluster(t)
		c.led()
		// Simulate member 2's member route being closed during a schema-changing upgrade.
		c.members[1].changes.TellThrough(nil)
		c.members[2].changes.SetAwaitingUpgrade(true)
		c.transfer(1, 2, 5, 1000)
		// Upgrade finishes and returns to serving before the console reads Current.
		c.members[2].changes.SetAwaitingUpgrade(false)
		c.want(2, messages.LeaderChangeOnRequest, want, false)

		// A later transfer without a note during normal serving still stays unknown.
		c.members[2].changes.TellThrough(nil)
		c.transfer(2, 1, 6, 2000)
		c.want(1, messages.LeaderChangeUnknown, map[string]any{"from": "192.0.2.2", "to": "192.0.2.1"}, true)
		c.transfer(1, 2, 7, 3000)
		c.wantUnknown(2)
	})

	t.Run("silent leader while awaiting upgrade still alerts", func(t *testing.T) {
		c := newChangeCluster(t)
		c.led()
		c.members[2].changes.SetAwaitingUpgrade(true)
		c.timeout(2, 1, 5, 3000)
		c.members[2].changes.SetAwaitingUpgrade(false)
		c.want(2, messages.LeaderChangeSilentLeader, map[string]any{"from": "192.0.2.1", "to": "192.0.2.2", "silent_ms": int64(1630), "election_timeout_ms": int64(1500)}, true)
	})

	t.Run("explicit stop note still takes precedence while awaiting upgrade", func(t *testing.T) {
		c := newChangeCluster(t)
		c.led()
		c.members[2].changes.SetAwaitingUpgrade(true)
		c.members[1].changes.AnnounceStop()
		c.transfer(1, 2, 5, 1000)
		c.members[2].changes.SetAwaitingUpgrade(false)
		c.want(2, messages.ErrorClusterLeadershipHandedOver, want, false)
	})

	t.Run("nil LeaderChanges ignores SetAwaitingUpgrade", func(t *testing.T) {
		var none *LeaderChanges
		none.SetAwaitingUpgrade(true)
		none.SetAwaitingUpgrade(false)
	})
}
