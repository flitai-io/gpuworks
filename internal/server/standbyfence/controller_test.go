package standbyfence_test

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/featuregate"
	"gpuworks.ai/gpuworks/internal/server/leaderterm"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/replicated"
	"gpuworks.ai/gpuworks/internal/server/standbyfence"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

type stubLimiter struct {
	limit api.PlatformLimit
}

func (s stubLimiter) PlatformLimit() api.PlatformLimit { return s.limit }

func openPair(t *testing.T) (*store.Store, *store.Store) {
	t.Helper()
	dsn := memdb.DSN(t, "")
	s1, err := store.Open(dsn, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s1.Close() })
	s2, err := store.Open(dsn, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	return s1, s2
}

func TestStandbyFenceBlocksWorkersUntilLiveActivateAndPropagatesToPeer(t *testing.T) {
	s1, s2 := openPair(t)
	if err := s1.SetStandbyFenceOffline(t.Context(), true, "blue-green shadow cluster", "cluster-install"); err != nil {
		t.Fatalf("SetStandbyFenceOffline: %v", err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	g1, g2 := replicated.NewGroup(log), replicated.NewGroup(log)
	c1, err := standbyfence.New(g1, s1, string(store.SettingStandbyFence), string(store.SettingWriteFreeze), log)
	if err != nil {
		t.Fatalf("standbyfence.New member 1: %v", err)
	}
	c2, err := standbyfence.New(g2, s2, string(store.SettingStandbyFence), string(store.SettingWriteFreeze), log)
	if err != nil {
		t.Fatalf("standbyfence.New member 2: %v", err)
	}
	if !c1.Fenced() || !c2.Fenced() {
		t.Fatalf("expected both members fenced on boot, got c1=%v c2=%v", c1.Fenced(), c2.Fenced())
	}

	var infraRan, activeRan, extRan atomic.Bool
	var onActivateCalled, fencedDuringOnActivate, activeDuringOnActivate atomic.Bool
	c1.SetOnActivate(func() {
		onActivateCalled.Store(true)
		fencedDuringOnActivate.Store(c1.Fenced())
		activeDuringOnActivate.Store(activeRan.Load())
	})
	activeStarted := make(chan struct{})
	workers := c1.GateWorkers([]leaderterm.Worker{
		leaderterm.Every("replicated_settings_follow", "follows replicated settings", func(context.Context) {
			infraRan.Store(true)
		}),
		leaderterm.Leader("controller", leaderterm.Forgets("test"), func(context.Context) {
			activeRan.Store(true)
			close(activeStarted)
		}),
		leaderterm.Leader("extension_custom", leaderterm.Forgets("test"), func(context.Context) {
			extRan.Store(true)
		}),
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, w := range workers {
		go w.Run(ctx)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !infraRan.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !infraRan.Load() {
		t.Fatal("infrastructure worker was unexpectedly fenced")
	}
	// Give active workers a brief window to prove they stay held while fenced.
	time.Sleep(50 * time.Millisecond)
	if activeRan.Load() || extRan.Load() {
		t.Fatalf("active workers ran while fenced: active=%v ext=%v", activeRan.Load(), extRan.Load())
	}

	// Activate live on member 1 without restart.
	st, err := c1.ActivateStandby(t.Context(), "admin", nil)
	if err != nil {
		t.Fatalf("ActivateStandby: %v", err)
	}
	if st.Fenced || c1.Fenced() {
		t.Fatalf("expected member 1 unfenced after activate, got %+v", st)
	}
	if !onActivateCalled.Load() || !fencedDuringOnActivate.Load() || activeDuringOnActivate.Load() {
		t.Fatalf("onActivate must run before clearing fence and unblocking workers: called=%v fencedDuring=%v activeDuring=%v",
			onActivateCalled.Load(), fencedDuringOnActivate.Load(), activeDuringOnActivate.Load())
	}
	select {
	case <-activeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("active worker did not unblock after live activation")
	}

	// Peer member 2 observes activation via replicated.Group.Refresh() without restart.
	if err := g2.Refresh(); err != nil {
		t.Fatalf("g2.Refresh: %v", err)
	}
	if c2.Fenced() {
		t.Fatal("member 2 stayed fenced after replicated refresh")
	}
}

func TestPlatformLimiterPrecedence(t *testing.T) {
	s1, _ := openPair(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	g := replicated.NewGroup(log)
	c, err := standbyfence.New(g, s1, string(store.SettingStandbyFence), string(store.SettingWriteFreeze), log)
	if err != nil {
		t.Fatal(err)
	}

	baseFull := stubLimiter{limit: api.PlatformLimit{Access: featuregate.Full}}
	baseLocked := stubLimiter{limit: api.PlatformLimit{
		Access: featuregate.Locked,
		Notice: messages.NewProductError(messages.ErrorPlatformLocked, "platform locked", nil),
	}}
	limFull := standbyfence.WrapPlatformLimiter(baseFull, c)
	limLocked := standbyfence.WrapPlatformLimiter(baseLocked, c)

	if got := limFull.PlatformLimit(); got.Access != featuregate.Full {
		t.Fatalf("normal state = %+v, want Full", got)
	}

	// Enable write-freeze: Full becomes ReadOnly, but an already-Locked base stays Locked.
	if _, err := c.SetWriteFreeze(t.Context(), true, "pre-cutover", "admin", nil); err != nil {
		t.Fatal(err)
	}
	if got := limFull.PlatformLimit(); got.Access != featuregate.ReadOnly || got.Notice.Code() != messages.ErrorMaintenanceWriteFrozen {
		t.Fatalf("frozen over Full = %+v, want ReadOnly MAINTENANCE_WRITE_FROZEN", got)
	}
	if got := limLocked.PlatformLimit(); got.Access != featuregate.Locked || got.Notice.Code() != messages.ErrorPlatformLocked {
		t.Fatalf("frozen over Locked = %+v, must keep stricter base Locked", got)
	}

	// Enable standby fence: takes precedence over everything with CLUSTER_STANDBY_FENCED.
	if err := s1.SetStandbyFenceOffline(t.Context(), true, "shadow", "install"); err != nil {
		t.Fatal(err)
	}
	if err := g.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got := limLocked.PlatformLimit(); got.Access != featuregate.Locked || got.Notice.Code() != messages.ErrorClusterStandbyFenced {
		t.Fatalf("fenced over Locked = %+v, want Locked CLUSTER_STANDBY_FENCED", got)
	}

	// Activate standby: falls back to write-freeze / base limiter cleanly.
	if _, err := c.ActivateStandby(t.Context(), "admin", nil); err != nil {
		t.Fatal(err)
	}
	if got := limFull.PlatformLimit(); got.Access != featuregate.ReadOnly || got.Notice.Code() != messages.ErrorMaintenanceWriteFrozen {
		t.Fatalf("after activate with freeze still on = %+v, want ReadOnly MAINTENANCE_WRITE_FROZEN", got)
	}
	if _, err := c.SetWriteFreeze(t.Context(), false, "", "admin", nil); err != nil {
		t.Fatal(err)
	}
	if got := limFull.PlatformLimit(); got.Access != featuregate.Full {
		t.Fatalf("after unfreeze = %+v, want Full", got)
	}
}

func TestControllerRefusesBootOnMalformedSettings(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  store.SettingKey
	}{
		{"standby_fence", store.SettingStandbyFence},
		{"write_freeze", store.SettingWriteFreeze},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.Open(memdb.DSN(t, ""), bus.New())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			if err := st.SetSetting(tc.key, "{not valid json"); err != nil {
				t.Fatal(err)
			}
			g := replicated.NewGroup(slog.New(slog.NewTextHandler(io.Discard, nil)))
			if _, err := standbyfence.New(g, st, string(store.SettingStandbyFence), string(store.SettingWriteFreeze), nil); err == nil {
				t.Fatalf("standbyfence.New succeeded with malformed %s row; must fail closed", tc.key)
			}
		})
	}
}
