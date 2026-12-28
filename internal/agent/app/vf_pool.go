package app

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/agent/gpu/cardsmoke"
	"gpuworks.ai/gpuworks/internal/proto"
)

const vfPoolSmokeIdleLimit = 5 * time.Second

// Keep the reservation separate from observed occupancy. No mutex spans
// an engine, driver, or occupancy callback.
type vfMaintenance struct {
	mu          sync.Mutex
	updating    int
	maintenance bool
	draining    bool
	pending     []func()
}

// A state update cannot be dropped, and applying it must never stall the ctrl
// inbound reader goroutine while a VF pool operation is underway. When no
// maintenance or deferred drain is active, apply runs synchronously on the
// caller; otherwise it is queued in FIFO order and drained off the reader
// goroutine once maintenance finishes.
func (o *vfMaintenance) applyDesired(apply func()) {
	o.mu.Lock()
	if o.maintenance || o.draining || len(o.pending) > 0 {
		o.pending = append(o.pending, apply)
		o.mu.Unlock()
		return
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

func (o *vfMaintenance) drainPending() {
	for {
		o.mu.Lock()
		if o.maintenance || len(o.pending) == 0 {
			o.draining = false
			o.mu.Unlock()
			return
		}
		next := o.pending[0]
		o.pending[0] = nil
		o.pending = o.pending[1:]
		if len(o.pending) == 0 {
			o.pending = nil
		}
		o.updating++
		o.mu.Unlock()
		func() {
			defer func() {
				o.mu.Lock()
				o.updating--
				o.mu.Unlock()
			}()
			next()
		}()
	}
}

func (o *vfMaintenance) maintenanceActive() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.maintenance
}

func (o *vfMaintenance) beginMaintenance() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.updating != 0 || o.maintenance || o.draining || len(o.pending) != 0 {
		return false
	}
	o.maintenance = true
	return true
}

func (o *vfMaintenance) endMaintenance() {
	o.mu.Lock()
	o.maintenance = false
	startDrain := len(o.pending) > 0 && !o.draining
	if startDrain {
		o.draining = true
	}
	o.mu.Unlock()
	if startDrain {
		go o.drainPending()
	}
}

func (o *cardOccupancy) changeVFPool(ctx context.Context, params json.RawMessage, prober gpu.Prober,
	driver string, doctor *atomic.Bool, smoke *cardsmoke.Runner, claims func() (map[string]bool, bool)) (proto.VFPoolResult, error) {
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
	if !smoke.WaitIdleAll(ctx, vfPoolSmokeIdleLimit) {
		return proto.VFPoolResult{}, busy
	}
	held, known := claims()
	if !known {
		return proto.VFPoolResult{}, busy
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return p.ChangeVFPool(ctx, req, func(id string) bool { return held[id] || o.foreign(id) })
}
