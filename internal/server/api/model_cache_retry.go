package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// retryModelCache asks the controller to restart a failed cache copy
// (controller.RetryCacheCopy); the controller owns cache intents.
func (a *apiHandlers) retryModelCache(w http.ResponseWriter, r *http.Request) {
	var request struct {
		StorageID uint `json:"storage_id"`
	}
	invalid := func(w http.ResponseWriter, _ error) {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "storage_id is required", map[string]any{"field": "storage_id", "detail": "storage_id is required"})
	}
	if !decodeJSONBodyAs(w, r, &request, jsonBody{Invalid: invalid}) {
		return
	}
	if request.StorageID == 0 {
		invalid(w, nil)
		return
	}
	modelID := parseUint(chi.URLParam(r, "id"))
	if modelID == 0 {
		writeErr(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	if _, err := a.d.Store.GetModel(modelID); err != nil {
		writeStoreErr(w, r, err)
		return
	}
	if _, err := a.d.Store.StorageByID(request.StorageID); err != nil {
		writeStoreErr(w, r, err)
		return
	}
	node, err := a.d.Store.NodeByUUID(chi.URLParam(r, "uuid"))
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	ref := store.FileRef{ModelID: modelID, NodeID: node.ID, StorageID: request.StorageID}
	if _, err := a.d.Store.ModelFileAt(ref); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeProductError(w, http.StatusConflict, ErrorModelCacheRetryBlocked, "no cache copy exists at this location", nil)
			return
		}
		writeStoreErr(w, r, err)
		return
	}
	if a.d.ModelTransfers == nil {
		writeProductError(w, http.StatusConflict, ErrorModelCacheRetryBlocked, "cache copy retry is not available", nil)
		return
	}
	var blocked *planning.CacheRetryBlocked
	switch err := a.d.ModelTransfers.RetryCacheCopy(r.Context(), ref); {
	case err == nil:
		_ = a.d.Store.AppendAudit(r.Context(), a.audit(r), a.auditModelObject(ref.ModelID), store.AuditResultOK, "")
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "pending"})
	case errors.As(err, &blocked):
		writeProductError(w, http.StatusConflict, ErrorModelCacheRetryBlocked, blocked.Detail, nil)
	case errors.Is(err, store.ErrStateChanged):
		writeProductError(w, http.StatusConflict, ErrorModelCacheRetryBlocked, "the copy changed while retrying; refresh and try again", nil)
	default:
		writeStoreErr(w, r, err)
	}
}
