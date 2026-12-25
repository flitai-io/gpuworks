package app

import (
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestVFPoolMaintenanceExclusion(t *testing.T) {
	var o cardOccupancy
	var doctor atomic.Bool
	req := []byte(`{"uuid":"pf","pcie_bdf":"0000:03:00.0","from_count":2,"count":0}`)
	reads := 0
	change := func(driver string) string {
		_, err := o.changeVFPool(t.Context(), req, &gpu.KunlunProber{}, driver, &doctor, func() (map[string]bool, bool) {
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
	if change("kube") != proto.ErrorVFPoolUnsupported || reads != 0 {
		t.Fatal("unsupported runtime reached maintenance")
	}
	var blocked string
	o.applyDesired(func() { blocked = change("docker") })
	if blocked != proto.ErrorVFPoolBusy || reads != 0 {
		t.Fatal("raced an incoming allocation")
	}
	doctor.Store(true)
	if change("docker") != proto.ErrorVFPoolBusy || reads != 0 || !doctor.Load() {
		t.Fatal("raced a diagnosis")
	}
	doctor.Store(false)
	if change("docker") != proto.ErrorVFPoolBusy || reads != 1 || doctor.Load() {
		t.Fatal("unknown claims must block the operation and release the lock")
	}
}

func TestVFPoolDoesNotLoseUpdates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var o cardOccupancy
		if !o.beginMaintenance() || o.beginMaintenance() {
			t.Fatal("maintenance not exclusive")
		}
		applied := false
		go o.applyDesired(func() {
			if !o.vfMaintenance.mu.TryLock() {
				t.Error("occupancy lock lent to engine")
				return
			}
			o.vfMaintenance.mu.Unlock()
			applied = true
		})
		synctest.Wait()
		if applied {
			t.Fatal("applied during maintenance")
		}
		o.endMaintenance()
		synctest.Wait()
		if !applied || !o.beginMaintenance() {
			t.Fatal("update lost or leaked reservation")
		}
		o.endMaintenance()
	})
}
