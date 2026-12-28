package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/partitioncap"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/rpccontext"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func poolDTO(pool *partitioncap.NativeVFPool) *dto.VFPool {
	if pool == nil {
		return nil
	}
	return &dto.VFPool{Count: pool.Count, Counts: pool.Counts, Busy: pool.Busy}
}

func (a *apiHandlers) changeVFPool(w http.ResponseWriter, r *http.Request) {
	var body dto.VFPoolChange
	if !decodeJSONBody(w, r, &body) {
		return
	}
	req := proto.VFPoolChange(body)
	if !req.Valid() {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "Specify a physical card and a valid VF transition.", map[string]any{"field": "count"})
		return
	}
	node, err := a.d.Store.NodeWithGPUs(chi.URLParam(r, "uuid"))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrNotFound) {
			status = http.StatusNotFound
		}
		writeErr(w, status, err)
		return
	}
	if a.d.CallNode == nil || !a.nodeHasCap(node.UUID, proto.CapVFPool) {
		writeUnavailable(w, ErrorNodeRPCUnavailable, "A connected agent with VF management is required.", nil)
		return
	}
	view := a.nodeConnectionView(*node)
	// Read claims directly rather than trusting a cached display snapshot.
	instances, err := a.d.Store.InstancesForNode(view.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	cards := planning.InstanceCards(instances)
	reports := partitioncap.Decode(planning.PartitionNode(&view))
	var pool *partitioncap.NativeVFPool
	reqBDF := accelerator.NormalizeBDF(req.BDF)
	for _, g := range view.GPUs {
		if g.UUID == req.UUID && accelerator.NormalizeBDF(g.PCIeBDF) == reqBDF {
			req.BDF = g.PCIeBDF
			pool = reports.NativePool(*planning.PartitionGPU(&g), func(i int) bool { return cards[planning.Card{NodeID: view.ID, Index: i}] })
			break
		}
	}
	if pool == nil || pool.Count != *req.From {
		writeProductError(w, http.StatusConflict, messages.ErrorVFPoolChanged, "Refresh the card inventory before changing this pool.", nil)
		return
	}
	if *req.To != 0 && !slices.Contains(pool.Counts, *req.To) {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "Unsupported VF count for this physical card.", map[string]any{"field": "count"})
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
		var refusal *proto.RPCError
		if errors.As(err, &refusal) {
			switch refusal.Code {
			case proto.ErrorVFPoolInvalid:
				writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "Invalid physical card or VF count.", map[string]any{"field": "count"})
				return
			case proto.ErrorVFPoolUnsupported:
				writeProductError(w, http.StatusConflict, messages.ErrorVFPoolChanged, "VF maintenance requires a supported host agent.", nil)
				return
			case proto.ErrorVFPoolBusy:
				writeProductError(w, http.StatusConflict, messages.ErrorVFPoolBusy, "Release the physical card and all virtual functions first.", nil)
				return
			}
		}
		writeProductError(w, http.StatusConflict, messages.ErrorVFPoolUnverified, "The agent could not verify the requested VF layout. Check the driver and refresh before retrying.", nil)
		return
	}
	_ = a.d.Store.AppendAudit(r.Context(), a.audit(r), store.NodeAuditObject(node), store.AuditResultOK, "")
	writeJSON(w, http.StatusOK, dto.VFPool{Count: *req.To})
}
