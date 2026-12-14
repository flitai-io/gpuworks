package app

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/proto"
)

func (o *cardOccupancy) handlesMaintenance(method string) bool {
	return method == proto.RPCNodeVFPool
}

func (o *cardOccupancy) changeVFPool(ctx context.Context, params json.RawMessage, prober gpu.Prober,
	driver string, doctor *atomic.Bool, claims func() (map[string]bool, bool)) proto.VFPoolResult {
	var req proto.VFPoolChange
	p, ok := prober.(*gpu.KunlunProber)
	if !ok || !accelerator.KunlunOAMVFRuntimeSupported(driver) || json.Unmarshal(params, &req) != nil || !req.Valid() {
		return proto.VFPoolResult{}
	}
	if !o.maintenance.TryLock() {
		return proto.VFPoolResult{Busy: true}
	}
	defer o.maintenance.Unlock()
	if !doctor.CompareAndSwap(false, true) {
		return proto.VFPoolResult{Busy: true}
	}
	defer doctor.Store(false)
	held, known := claims()
	if !known {
		return proto.VFPoolResult{Busy: true}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return p.ChangeVFPool(ctx, req, func(id string) bool { return held[id] || o.foreign(id) })
}
