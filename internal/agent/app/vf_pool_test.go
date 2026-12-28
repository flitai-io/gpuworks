package app

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/engine"
	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/agent/gpu/cardsmoke"
	"gpuworks.ai/gpuworks/internal/agent/runtime/recording"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestVFPoolMaintenanceExclusion(t *testing.T) {
	var o cardOccupancy
	var doctor atomic.Bool
	req := []byte(`{"uuid":"pf","pcie_bdf":"0000:03:00.0","from_count":2,"count":0}`)
	reads := 0
	change := func(driver string, smoke *cardsmoke.Runner) string {
		_, err := o.changeVFPool(t.Context(), req, &gpu.KunlunProber{}, driver, &doctor, smoke, func() (map[string]bool, bool) {
			reads++
			return nil, false // no initial desired state, never touch hardware
		})
		var refusal *proto.RPCError
		if !errors.As(err, &refusal) {
			t.Fatalf("uncoded refusal: %v", err)
		}
		return refusal.Code
	}
	if (&nodeCards{}).handler(proto.RPCNodeVFPool) == nil {
		t.Fatal("missing VF pool handler on nodeCards")
	}
	if change("kube", nil) != proto.ErrorVFPoolUnsupported || reads != 0 {
		t.Fatal("unsupported runtime reached maintenance")
	}
	var blocked string
	o.applyDesired(func() { blocked = change("docker", nil) })
	if blocked != proto.ErrorVFPoolBusy || reads != 0 {
		t.Fatal("raced an incoming allocation")
	}
	doctor.Store(true)
	if change("docker", nil) != proto.ErrorVFPoolBusy || reads != 0 || !doctor.Load() {
		t.Fatal("raced a diagnosis")
	}
	doctor.Store(false)
	if change("docker", nil) != proto.ErrorVFPoolBusy || reads != 1 || doctor.Load() {
		t.Fatal("unknown claims must block the operation and release the lock")
	}
}

func TestVFPoolApplyDesiredDoesNotBlockCtrlAndDrainsInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var o cardOccupancy
		if !o.beginMaintenance() || o.beginMaintenance() {
			t.Fatal("maintenance not exclusive")
		}
		var order []int
		// Calling applyDesired synchronously (as the ctrl reader goroutine does)
		// must return immediately without waiting for endMaintenance.
		for _, id := range []int{1, 2, 3} {
			o.applyDesired(func() {
				if !o.vfMaintenance.mu.TryLock() {
					t.Error("occupancy lock lent to engine")
					return
				}
				o.vfMaintenance.mu.Unlock()
				order = append(order, id)
			})
		}
		if len(order) != 0 {
			t.Fatalf("applied during maintenance: %v", order)
		}
		o.endMaintenance()
		synctest.Wait()
		if !slices.Equal(order, []int{1, 2, 3}) || !o.beginMaintenance() {
			t.Fatalf("order=%v, want [1 2 3] and reservation released", order)
		}
		o.endMaintenance()
	})
}

func TestVFPoolCoordinatesWithCardSmoke(t *testing.T) {
	t.Run("stuck smoke check rejects VF pool change as busy", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var o cardOccupancy
			var doctor atomic.Bool
			runner := cardsmoke.New(cardsmoke.Config{})
			end := runner.Begin("pci:0000:03:00.0")
			defer end()

			req := []byte(`{"uuid":"pf","pcie_bdf":"0000:03:00.0","from_count":2,"count":0}`)
			reads := 0
			_, err := o.changeVFPool(t.Context(), req, &gpu.KunlunProber{}, "docker", &doctor, runner, func() (map[string]bool, bool) {
				reads++
				return nil, false
			})
			var refusal *proto.RPCError
			if !errors.As(err, &refusal) || refusal.Code != proto.ErrorVFPoolBusy {
				t.Fatalf("err = %v, want %s", err, proto.ErrorVFPoolBusy)
			}
			if reads != 0 || doctor.Load() || o.maintenanceActive() {
				t.Fatalf("leaked state after busy smoke check: reads=%d doctor=%v maint=%v", reads, doctor.Load(), o.maintenanceActive())
			}
		})
	})

	t.Run("cancellable background smoke check yields to VF pool change", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var o cardOccupancy
			var doctor atomic.Bool
			started := make(chan struct{})
			yielded := make(chan struct{})
			runner := cardsmoke.New(cardsmoke.Config{
				Cards: func(context.Context) []cardsmoke.Card {
					return []cardsmoke.Card{{Ident: "pci:0000:03:00.0", Visible: "0"}}
				},
				Try: func(ctx context.Context, _ cardsmoke.Card) error {
					close(started)
					<-ctx.Done()
					close(yielded)
					return ctx.Err()
				},
				Timeout: 10 * time.Second,
			})
			go runner.RunOnce(t.Context())
			<-started

			req := []byte(`{"uuid":"pf","pcie_bdf":"0000:03:00.0","from_count":2,"count":0}`)
			reads := 0
			_, err := o.changeVFPool(t.Context(), req, &gpu.KunlunProber{}, "docker", &doctor, runner, func() (map[string]bool, bool) {
				reads++
				return nil, false // stop cleanly after passing the smoke gate
			})
			<-yielded
			var refusal *proto.RPCError
			if !errors.As(err, &refusal) || refusal.Code != proto.ErrorVFPoolBusy || reads != 1 {
				t.Fatalf("expected smoke check to yield before reaching claims: err=%v reads=%d", err, reads)
			}
		})
	})
}

type orphanListDriver struct {
	*recording.Driver
	mu        sync.Mutex
	listed    []string
	listCalls int
	removed   []string
}

func (d *orphanListDriver) ListContainers(context.Context) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.listCalls++
	return append([]string(nil), d.listed...), nil
}

func (d *orphanListDriver) Remove(ctx context.Context, name string) error {
	d.mu.Lock()
	d.removed = append(d.removed, name)
	d.mu.Unlock()
	return d.Driver.Remove(ctx, name)
}

func (d *orphanListDriver) snapshot() (int, []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.listCalls, append([]string(nil), d.removed...)
}

func TestVFPoolDeferredStateSyncOrdersCleanupAndAcceleratorAfterDesired(t *testing.T) {
	old := acceleratorRestartDelay
	acceleratorRestartDelay = 0
	t.Cleanup(func() { acceleratorRestartDelay = old })

	const keepUUID = "inst-keep"
	const orphanUUID = "inst-orphan"

	t.Run("non-idle desired sync defers cleanup and accelerator switch until after SetDesiredFull", func(t *testing.T) {
		drv := &orphanListDriver{
			Driver: recording.New(filepath.Join(t.TempDir(), "rec.jsonl")),
			listed: []string{"gpuworks-" + keepUUID, "gpuworks-" + orphanUUID},
		}
		n := newNodeRuntime(slog.New(slog.DiscardHandler), drv,
			filepath.Join(t.TempDir(), "models"), "", &gpu.FixedProber{VendorName: "ascend"}, nil, engine.WithNetworkInterfaceResolver(nil))
		probe := newRestartProbe(nil)
		n.cards.accelerator.preference = proto.AcceleratorPreferenceAuto
		n.cards.accelerator.restart = probe.restart

		if !n.cardWork().occupancy.beginMaintenance() {
			t.Fatal("failed to enter VF maintenance")
		}
		n.OnStateSync(t.Context(), proto.DesiredState{
			Instances:             []proto.InstanceDesiredState{{UUID: keepUUID, DesiredState: "running", Image: "img:1"}},
			OrphanCleanup:         true,
			AcceleratorPreference: "nvidia",
		})

		// While maintenance is active, neither CleanupOrphans nor
		// applyAcceleratorPreference may run ahead of the queued SetDesiredFull.
		listCalls, removed := drv.snapshot()
		if listCalls != 0 || len(removed) != 0 {
			t.Fatalf("CleanupOrphans ran during maintenance: listCalls=%d removed=%v", listCalls, removed)
		}
		if probe.count() != 0 || storedPreference(t, n) != "" {
			t.Fatalf("applyAcceleratorPreference ran during maintenance: restarts=%d pref=%q", probe.count(), storedPreference(t, n))
		}

		// End maintenance and wait for the deferred drain to finish.
		n.cardWork().occupancy.endMaintenance()
		deadline := time.Now().Add(5 * time.Second)
		for {
			calls, _ := drv.snapshot()
			if calls >= 1 && n.cardWork().occupancy.beginMaintenance() {
				n.cardWork().occupancy.endMaintenance()
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("deferred OnStateSync never drained: listCalls=%d", calls)
			}
			time.Sleep(5 * time.Millisecond)
		}

		// SetDesiredFull ran before CleanupOrphans (keeping keepUUID and sweeping
		// only orphanUUID) and before applyAcceleratorPreference (node is non-idle,
		// so accelerator switch is deferred rather than restarting).
		_, removed = drv.snapshot()
		if !slices.Equal(removed, []string{"gpuworks-" + orphanUUID}) {
			t.Fatalf("removed = %v, want only %q", removed, "gpuworks-"+orphanUUID)
		}
		if probe.count() != 0 || storedPreference(t, n) != "" {
			t.Fatalf("applyAcceleratorPreference switched on a non-idle desired sync: restarts=%d pref=%q", probe.count(), storedPreference(t, n))
		}
	})

	t.Run("idle desired sync sweeps orphans and applies accelerator switch when maintenance ends", func(t *testing.T) {
		drv := &orphanListDriver{
			Driver: recording.New(filepath.Join(t.TempDir(), "rec.jsonl")),
			listed: []string{"gpuworks-" + orphanUUID},
		}
		n := newNodeRuntime(slog.New(slog.DiscardHandler), drv,
			filepath.Join(t.TempDir(), "models"), "", &gpu.FixedProber{VendorName: "ascend"}, nil, engine.WithNetworkInterfaceResolver(nil))
		probe := newRestartProbe(nil)
		n.cards.accelerator.preference = proto.AcceleratorPreferenceAuto
		n.cards.accelerator.restart = probe.restart

		if !n.cardWork().occupancy.beginMaintenance() {
			t.Fatal("failed to enter VF maintenance")
		}
		n.OnStateSync(t.Context(), proto.DesiredState{
			OrphanCleanup:         true,
			AcceleratorPreference: "nvidia",
		})
		listCalls, removed := drv.snapshot()
		if listCalls != 0 || len(removed) != 0 || probe.count() != 0 || storedPreference(t, n) != "" {
			t.Fatalf("ran during maintenance: listCalls=%d removed=%v restarts=%d pref=%q", listCalls, removed, probe.count(), storedPreference(t, n))
		}

		n.cardWork().occupancy.endMaintenance()
		probe.wait(t)
		if got := storedPreference(t, n); got != "nvidia" {
			t.Fatalf("stored preference = %q, want nvidia", got)
		}
		_, removed = drv.snapshot()
		if !slices.Equal(removed, []string{"gpuworks-" + orphanUUID}) {
			t.Fatalf("removed = %v, want %q", removed, "gpuworks-"+orphanUUID)
		}
	})
}
