package app

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/agent/gpu/cardsmoke"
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
