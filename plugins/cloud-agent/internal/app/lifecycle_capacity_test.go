package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/store"
)

func occupiedWorkspace(t *testing.T, l *Lifecycle, id string, last int64) store.Workspace {
	t.Helper()
	w := store.Workspace{ID: id, UserID: "owner", DeploymentID: "deploy"}
	if err := l.Store.CreateWorkspace(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if err := l.Store.SaveLease(context.Background(), store.Lease{WorkspaceID: id, SandboxID: "sandbox-" + id, OperationID: "operation-" + id, State: "running", LastActive: last, BrokerGeneration: "previous-generation", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestCapacityDemandSavesLeastRecentIdleBeforeDeadline(t *testing.T) {
	l, w, f := setup(t)
	l.Capacity = 2
	l.Idle = time.Hour
	old := occupiedWorkspace(t, l, "old", time.Now().Add(-time.Minute).Unix())
	recent := occupiedWorkspace(t, l, "recent", time.Now().Unix())
	if _, err := l.Wake(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	before, _ := l.Store.Lease(context.Background(), old.ID)
	after, _ := l.Store.Lease(context.Background(), recent.ID)
	if before.State != "stopped" || before.BrokerGeneration != "" || after.State != "running" || f.stops.Load() != 1 || f.creates.Load() != 1 {
		t.Fatal("demand did not release only the least recent idle slot")
	}
}

func TestCapacityDemandNeverParksProtectedWorkspace(t *testing.T) {
	for _, kind := range []string{"queued", "running", "unknown", "activity", "runtime-active", "configuring", "unknown-lease", "unobserved", "save-error", "unconfirmed"} {
		t.Run(kind, func(t *testing.T) {
			l, w, f := setup(t)
			l.Capacity = 1
			l.Idle = time.Hour
			other := occupiedWorkspace(t, l, "other", time.Now().Unix())
			ctx := context.Background()
			switch kind {
			case "queued", "running", "unknown":
				if _, _, err := l.Store.SubmitRun(ctx, store.Task{ID: "task", WorkspaceID: other.ID}, "key", "pending input"); err != nil {
					t.Fatal(err)
				}
				if kind != "queued" {
					if _, err := l.Store.ClaimRun(ctx, "task"); err != nil {
						t.Fatal(err)
					}
				}
				if kind == "unknown" {
					if _, err := l.Store.FinishRun(ctx, "task", "unknown", "unconfirmed native run", ""); err != nil {
						t.Fatal(err)
					}
				}
			case "activity":
				l.lock(other.ID).active = 1
			case "runtime-active":
				f.active = true
			case "configuring", "unknown-lease":
				lease, _ := l.Store.Lease(ctx, other.ID)
				lease.State = "configuring"
				if kind == "unknown-lease" {
					lease.State = "unknown"
				}
				l.Store.SaveLease(ctx, lease)
			case "unobserved":
				f.known = false
			case "save-error":
				f.saveErr = errors.New("storage unavailable")
			case "unconfirmed":
				f.confirmed = false
			}
			if _, err := l.Wake(ctx, w); !errors.Is(err, ErrCapacity) {
				t.Fatalf("protected capacity result: %v", err)
			}
			if f.stops.Load() != 0 || f.creates.Load() != 0 {
				t.Fatal("protected workspace was stopped or overcommitted")
			}
			lease, _ := l.Store.Lease(ctx, other.ID)
			if lease.State == "stopped" || lease.BrokerGeneration != "previous-generation" {
				t.Fatal("unconfirmed save revoked ownership or freed capacity")
			}
		})
	}
}

func TestCapacityDemandSkipsLockedPeerInsteadOfDeadlocking(t *testing.T) {
	l, w, f := setup(t)
	l.Capacity = 1
	other := occupiedWorkspace(t, l, "other", time.Now().Unix())
	key := l.lock(other.ID)
	key.mu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	completed := make(chan error, 1)
	go func() { _, err := l.Wake(ctx, w); completed <- err }()
	select {
	case err := <-completed:
		if !errors.Is(err, ErrCapacity) {
			t.Error(err)
		}
	case <-time.After(200 * time.Millisecond):
		key.mu.Unlock()
		t.Fatal("capacity reclaim waited on peer lock while holding createMu")
	}
	key.mu.Unlock()
	if f.stops.Load() != 0 {
		t.Fatal("parked a peer with an in-progress lifecycle operation")
	}
	if _, err := l.Wake(ctx, w); err != nil {
		t.Fatal(err)
	}
	if f.stops.Load() != 1 {
		t.Fatal("released peer was not reconsidered")
	}
}
