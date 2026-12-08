package api

import (
	"encoding/json"
	"net/http"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/rpccontext"
)

// Extraction is an explicit write. The model preview and registration
// endpoints continue to inspect the resulting directory read-only.
func (a *apiHandlers) unpackLocalModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NodeUUID  string `json:"node_uuid"`
		Path      string `json:"path"`
		StorageID uint   `json:"storage_id"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if a.d.CallNode == nil {
		writeProductError(w, 503, ErrorNodeRPCUnavailable, "node RPC is not configured", nil)
		return
	}
	node, err := a.d.Store.NodeByUUID(req.NodeUUID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	st, err := a.localStorageForNode(0, node, req.StorageID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if st.Type != proto.StorageLocal {
		writeProductError(w, 400, ErrorStorageTypeInvalid, "select a local storage", nil)
		return
	}
	if err = a.d.Store.StorageAcceptsWrites(st); err != nil {
		writeStorageWriteErr(w, st, err)
		return
	}
	if _, err = a.namedStorageFilesNode(st, node.UUID, storageFilesNeed{write: true}); err != nil {
		writeStorageFilesErr(w, err)
		return
	}
	identity, err := a.d.Store.EnsureControlPlaneIdentity()
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	ctx, cancel := rpccontext.WithTimeout(r.Context(), 2*time.Hour)
	defer cancel()
	raw, err := a.d.CallNode(ctx, node.UUID, proto.RPCModelUnpackTar, proto.ModelUnpackTarParams{StorageID: st.ID, Path: req.Path, Staging: proto.StorageUploadStagingRel(identity.ID, auth.NewUUID())})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var result struct {
		Path string `json:"path"`
	}
	if err = json.Unmarshal(raw, &result); err != nil || result.Path == "" {
		writeProductError(w, 502, ErrorNodeRPCUnavailable, "node returned no unpacked model path", nil)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
