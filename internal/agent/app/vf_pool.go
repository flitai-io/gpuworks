package app

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Keep the reservation separate from observed occupancy. No mutex spans
// an engine, driver, or occupancy callback.
type vfMaintenance struct {
	mu          sync.Mutex
	updating    int
	maintenance chan struct{}
}

// A state update cannot be dropped. Wait for the current driver operation,
// then reserve a turn before exposing the new desired state to the engine.
// Maintenance, in contrast, is a user request and can fail fast.
func (o *vfMaintenance) applyDesired(apply func()) {
	o.mu.Lock()
	for o.maintenance != nil {
		done := o.maintenance
		o.mu.Unlock()
		<-done
		o.mu.Lock()
	}
	o.updating++
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		o.updating--
		o.mu.Unlock()
	}()
	apply()
}

func (o *vfMaintenance) beginMaintenance() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.updating != 0 || o.maintenance != nil {
		return false
	}
	o.maintenance = make(chan struct{})
	return true
}

func (o *vfMaintenance) endMaintenance() {
	o.mu.Lock()
	defer o.mu.Unlock()
	close(o.maintenance)
	o.maintenance = nil
}

func (o *cardOccupancy) changeVFPool(ctx context.Context, params json.RawMessage, prober gpu.Prober,
	driver string, doctor *atomic.Bool, claims func() (map[string]bool, bool)) (proto.VFPoolResult, error) {
	var req proto.VFPoolChange
	p, ok := prober.(gpu.VFPoolManager)
	if !ok || !p.VFPoolSupported(driver) {
		return proto.VFPoolResult{}, &proto.RPCError{Code: proto.ErrorVFPoolUnsupported, Message: "VF maintenance is unavailable on this host"}
	}
	if json.Unmarshal(params, &req) != nil || !req.Valid() {
		return proto.VFPoolResult{}, &proto.RPCError{Code: proto.ErrorVFPoolInvalid, Message: "invalid VF pool transition"}
	}
	busy := &proto.RPCError{Code: proto.ErrorVFPoolBusy, Message: "cannot establish exclusive access to the card"}
	if !o.beginMaintenance() {
		return proto.VFPoolResult{}, busy
	}
	defer o.endMaintenance()
	if !doctor.CompareAndSwap(false, true) {
		return proto.VFPoolResult{}, busy
	}
	defer doctor.Store(false)
	held, known := claims()
	if !known {
		return proto.VFPoolResult{}, busy
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return p.ChangeVFPool(ctx, req, func(id string) bool { return held[id] || o.foreign(id) })
}
