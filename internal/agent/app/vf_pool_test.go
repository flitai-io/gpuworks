package app

import (
	"sync/atomic"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestVFPoolMaintenanceExclusion(t *testing.T) {
	var o cardOccupancy
	var doctor atomic.Bool
	req := []byte(`{"uuid":"pf","pcie_bdf":"0000:03:00.0","from_count":2,"count":0}`)
	reads := 0
	change := func(driver string) proto.VFPoolResult {
		return o.changeVFPool(t.Context(), req, &gpu.KunlunProber{}, driver, &doctor, func() (map[string]bool, bool) {
			reads++
			return nil, false // no initial desired state, never touch hardware
		})
	}
	if !o.handlesMaintenance(proto.RPCNodeVFPool) || o.handlesMaintenance(proto.RPCNodeCardRecheck) {
		t.Fatal("wrong maintenance RPC")
	}
	if change("kube").Verified || reads != 0 {
		t.Fatal("unsupported runtime reached maintenance")
	}
	o.maintenance.RLock()
	blocked := change("docker")
	o.maintenance.RUnlock()
	if !blocked.Busy || reads != 0 {
		t.Fatal("raced an incoming allocation")
	}
	doctor.Store(true)
	if !change("docker").Busy || reads != 0 || !doctor.Load() {
		t.Fatal("raced a diagnosis")
	}
	doctor.Store(false)
	if !change("docker").Busy || reads != 1 || doctor.Load() {
		t.Fatal("unknown claims must block the operation and release the lock")
	}
}
