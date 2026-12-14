package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/rpccontext"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The same inventory rules power the action on the physical card and its POST.
// Never infer a free PF from missing children of a held card.
func vfPool(node *store.Node, pf store.GPU, alloc map[int]planning.GPUAllocation) *dto.VFPool {
	if node.State != store.NodeStateOnline || !accelerator.KunlunOAMVFRuntimeSupported(node.RuntimeDriver) ||
		!accelerator.KunlunOAMPoolParent(pf.Vendor, pf.Name, pf.ArchID, pf.MemoryTotal) ||
		pf.Index < 0 || pf.UUID == "" || pf.PCIeBDF == "" || pf.PhysicalFunctionBDF != "" {
		return nil
	}
	pool := &dto.VFPool{}
	check := func(g store.GPU) {
		if len(alloc[g.Index].Instances) > 0 || len(g.ForeignUse()) > 0 || g.SchedulingHeldBy != "" {
			pool.Busy = append(pool.Busy, g.Index)
		}
	}
	check(pf)
	for _, g := range node.GPUs {
		if g.PhysicalFunctionBDF == "" || accelerator.NormalizeBDF(g.PhysicalFunctionBDF) != accelerator.NormalizeBDF(pf.PCIeBDF) {
			continue
		}
		if g.Index < 0 || g.Ownership != "" {
			return nil
		}
		pool.Count++
		check(g)
	}
	if pool.Count == 0 && pf.Healthy() {
		return pool
	}
	if (pool.Count == 2 || pool.Count == 4) && pf.Ownership == accelerator.CardHeldElsewhere {
		return pool
	}
	return nil
}

func (a *apiHandlers) changeVFPool(w http.ResponseWriter, r *http.Request) {
	var body dto.VFPoolChange
	if !decodeJSONBody(w, r, &body) {
		return
	}
	req := proto.VFPoolChange(body)
	if !req.Valid() {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "Specify a physical card and a transition between zero and two or four VFs.", map[string]any{"field": "count"})
		return
	}
	node, err := a.d.Store.NodeWithGPUs(chi.URLParam(r, "uuid"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if a.d.CallNode == nil || !a.nodeHasCap(node.UUID, proto.CapVFPool) {
		writeProductError(w, http.StatusServiceUnavailable, ErrorNodeRPCUnavailable, "A connected agent with VF management is required.", nil)
		return
	}
	view := a.nodeConnectionView(*node)
	// Read claims directly rather than trusting a cached display snapshot.
	instances, err := a.d.Store.InstancesForNode(view.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	deps, err := a.d.Store.LedgerDeployments()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	alloc, err := planning.FleetAllocations(a.d.Store, []store.Node{view}, instances, deps)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	var pool *dto.VFPool
	for _, g := range view.GPUs {
		if g.UUID == req.UUID && g.PCIeBDF == req.BDF {
			pool = vfPool(&view, g, alloc[view.ID])
			break
		}
	}
	if pool == nil || pool.Count != *req.From {
		writeProductError(w, http.StatusConflict, messages.ErrorVFPoolChanged, "Refresh the card inventory before changing this pool.", nil)
		return
	}
	if len(pool.Busy) > 0 {
		writeProductError(w, http.StatusConflict, messages.ErrorVFPoolBusy, "Release the physical card and all virtual functions first.", nil)
		return
	}
	ctx, cancel := rpccontext.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	raw, err := a.d.CallNode(ctx, node.UUID, proto.RPCNodeVFPool, req)
	a.gpuCacheMu.Lock()
	a.gpuCache = nil
	a.gpuCacheMu.Unlock()
	var result proto.VFPoolResult
	if err != nil || json.Unmarshal(raw, &result) != nil || !result.Verified {
		if result.Busy {
			writeProductError(w, http.StatusConflict, messages.ErrorVFPoolBusy, "Release the physical card and all virtual functions first.", nil)
			return
		}
		writeProductError(w, http.StatusConflict, messages.ErrorVFPoolUnverified, "The agent could not verify the requested VF layout. Check the driver and refresh before retrying.", nil)
		return
	}
	writeJSON(w, http.StatusOK, dto.VFPool{Count: *req.To})
}
