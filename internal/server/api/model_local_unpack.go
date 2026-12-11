package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/rpccontext"
)

// Extraction is an explicit write. The model preview and registration
// endpoints continue to inspect the resulting directory read-only.
func (a *apiHandlers) unpackLocalModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Async     bool   `json:"async"`
		JobID     string `json:"job_id"`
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
		writeStoreErr(w, r, err)
		return
	}
	offline := func() bool { return a.d.Online != nil && !a.d.Online(node.UUID) }
	if offline() {
		writeProductError(w, 503, ErrorNodeOffline, "node is offline", map[string]any{"node": nodeDisplayName(node)})
		return
	}
	st, err := a.localStorageForNode(0, node, req.StorageID)
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	if st.Type != proto.StorageLocal {
		writeProductError(w, 400, ErrorStorageTypeInvalid, "select a local storage", nil)
		return
	}
	if err = a.d.Store.StorageAcceptsWrites(st); err != nil {
		writeStorageWriteErr(w, r, st, err)
		return
	}
	if _, err = a.namedStorageFilesNode(st, node.UUID, storageFilesNeed{write: true}); err != nil {
		writeStorageFilesErr(w, r, err)
		return
	}
	identity, err := a.d.Store.EnsureControlPlaneIdentity()
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	method, timeout := proto.RPCModelUnpackTar, 2*time.Hour
	if req.Async || req.JobID != "" {
		method, timeout = proto.RPCStorageModelUnpackJob, storageFilesRPCTimeout
	}
	ctx, cancel := rpccontext.WithTimeout(r.Context(), timeout)
	defer cancel()
	raw, err := a.d.CallNode(ctx, node.UUID, method, proto.ModelUnpackTarParams{JobID: req.JobID, StorageID: st.ID, Path: req.Path, Staging: proto.StorageUploadStagingRel(identity.ID, auth.NewUUID())})
	if err != nil {
		var rpc *proto.RPCError
		switch {
		case errors.Is(err, proto.ErrRPCUnknownMethod):
			writeProductError(w, 409, messages.ErrorAgentUpgradeRequired, "upgrade the agent to unpack this model", nil)
		case errors.As(err, &rpc) && rpc.Code == proto.ErrorModelUnpackBusy:
			writeProductError(w, 503, rpc.Code, rpc.Message, nil)
		case errors.As(err, &rpc) && rpc.Code == proto.ErrorModelUnpackJobGone:
			writeProductError(w, 410, rpc.Code, rpc.Message, nil)
		case errors.As(err, &rpc) && rpc.Code == proto.ErrorModelArchiveDestinationExists:
			writeProductError(w, 409, rpc.Code, rpc.Message, rpc.Params)
		case offline():
			writeProductError(w, 503, ErrorNodeOffline, "node is offline", map[string]any{"node": nodeDisplayName(node)})
		default:
			writeStorageFilesErr(w, r, storageFilesAgentErr(&storageFilesTarget{storage: st, node: node}, err))
		}
		return
	}
	var result proto.ModelUnpackResult
	if err = json.Unmarshal(raw, &result); err != nil || (result.Path == "" && (method != proto.RPCStorageModelUnpackJob || result.JobID == "")) {
		writeProductError(w, 502, proto.ErrorModelUnpackResponseInvalid, "node returned no unpacked model path", nil)
		return
	}
	if result.Path == "" {
		writeJSON(w, http.StatusAccepted, result)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
