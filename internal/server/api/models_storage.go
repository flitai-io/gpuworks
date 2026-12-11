package api

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Model operations that name a storage: download into it, copy between two
// locations, delete from it. Every write first asks the storage whether it
// accepts writes (store.StorageAcceptsWrites), which is what "disabled" means.

// targetStorage resolves the storage a request names; zero is the default
// storage, falling back to the default local storage.
func (a *apiHandlers) targetStorage(id uint) (*store.Storage, error) {
	if id != 0 {
		return a.d.Store.StorageByID(id)
	}
	if row, err := a.d.Store.DefaultStorage(); err == nil {
		return row, nil
	}
	return a.d.Store.StorageByID(a.d.Store.DefaultLocalStorageID())
}

// localStorageForNode is the local storage a per-node request without a
// storage means: the requested one, the node's existing copy's, or the
// default local storage.
func (a *apiHandlers) localStorageForNode(modelID uint, node *store.Node, requested uint) (*store.Storage, error) {
	if requested != 0 {
		return a.d.Store.StorageByID(requested)
	}
	if current, err := a.d.Store.ModelFileByModelNode(modelID, node.ID); err == nil {
		return a.d.Store.StorageByID(current.StorageID)
	}
	return a.d.Store.StorageByID(a.d.Store.DefaultLocalStorageID())
}

func writeStorageWriteErr(w http.ResponseWriter, r *http.Request, storage *store.Storage, err error) {
	switch {
	case errors.Is(err, store.ErrStorageDisabled):
		writeProductError(w, http.StatusConflict, ErrorStorageDisabled, "storage "+storage.Name+" is read-only (disabled)", map[string]any{"storage": storage.Name})
	case errors.Is(err, store.ErrStorageNotWritable):
		writeProductError(w, http.StatusConflict, ErrorStorageNotWritable, "no node can write to storage "+storage.Name, map[string]any{"storage": storage.Name})
	default:
		writeStoreErr(w, r, err)
	}
}

// downloadModel starts a public download into a storage: onto each named node
// for a local storage, or once through a writer node for a shared storage.
func (a *apiHandlers) downloadModel(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	var req struct {
		NodeUUID  string   `json:"node_uuid"`
		NodeUUIDs []string `json:"node_uuids"`
		StorageID uint     `json:"storage_id"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	m, err := a.d.Store.GetModel(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if strings.EqualFold(strings.TrimSpace(m.Source), "local") {
		writeProductError(w, http.StatusBadRequest, ErrorLocalModelPublicDownload, "local models cannot be downloaded from a public repository", nil)
		return
	}
	uuids := req.NodeUUIDs
	if strings.TrimSpace(req.NodeUUID) != "" {
		uuids = append([]string{strings.TrimSpace(req.NodeUUID)}, uuids...)
	}
	var storage *store.Storage
	if req.StorageID == 0 && len(uuids) == 1 {
		node, err := a.d.Store.NodeByUUID(uuids[0])
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		storage, err = a.localStorageForNode(m.ID, node, 0)
		if err != nil {
			writeStoreErr(w, r, err)
			return
		}
	} else if storage, err = a.targetStorage(req.StorageID); err != nil {
		writeStoreErr(w, r, err)
		return
	}
	if err := a.d.Store.StorageAcceptsWrites(storage); err != nil {
		writeStorageWriteErr(w, r, storage, err)
		return
	}
	if proto.StorageShared(storage.Type) {
		if len(uuids) > 1 {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "choose exactly one writer for a shared storage", map[string]any{"field": "node_uuids", "detail": "choose exactly one writer for a shared storage"})
			return
		}
		writerUUID := ""
		if len(uuids) == 1 {
			writerUUID = strings.TrimSpace(uuids[0])
			if writerUUID == "" {
				writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "writer node cannot be empty", map[string]any{"field": "node_uuids", "detail": "writer node cannot be empty"})
				return
			}
		}
		a.downloadIntoShared(w, m, storage, writerUUID)
		return
	}
	if len(uuids) == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorModelPathRequired, "choose the nodes to download onto", nil)
		return
	}
	// downloading counts the nodes left downloading; a node that already
	// holds the model is left as it is, as a shared storage that holds it is
	// (downloadIntoShared).
	downloading := 0
	for _, uuid := range uuids {
		node, err := a.d.Store.NodeByUUID(uuid)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if _, applies, err := a.d.Store.EffectiveStorageForNode(storage, node); err != nil || !applies {
			writeProductError(w, http.StatusConflict, ErrorStorageUnavailableOnNode, "storage "+storage.Name+" does not apply to node "+nodeDisplayName(node), map[string]any{"node": node.UUID, "storage": storage.Name})
			return
		}
		if err := deployment.AdmitModelDownloadNode(m, node); err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		if _, err := planning.ModelWeightsFetch(a.d.Store, a.networks().Resolve, node, m); err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		ref := store.FileRef{ModelID: m.ID, StorageID: storage.ID, NodeID: node.ID}
		current, err := a.d.Store.ModelFileAt(ref)
		if err == nil && current.State == proto.MFSyncing {
			writeProductError(w, http.StatusConflict, ErrorPeerSyncActive, "cancel the active peer sync before starting public download", nil)
			return
		}
		// Every preparation names a new transfer, which would restart a
		// download already under way; asking again leaves that one running.
		if err == nil && current.Ready() {
			continue
		}
		downloading++
		if err == nil && current.Acquisition == proto.ModelAcquireDownload && store.TransferUnderWay(current) {
			if err := a.d.Store.SetDownloadDeployment(current.ID, current.TransferID, 0); err != nil {
				writeStoreErr(w, r, err)
				return
			}
			continue
		}
		if _, err := a.d.Store.PrepareModelDownload(ref, relPath(m)); err != nil {
			var occupied *store.ModelFilePathOccupiedError
			if errors.As(err, &occupied) {
				writeErr(w, http.StatusConflict, deployment.ModelFilePathProductError(err))
			} else {
				writeErr(w, http.StatusInternalServerError, err)
			}
			return
		}
		if a.d.NodeSync != nil {
			if err := a.d.NodeSync.SyncNode(node.UUID); err != nil {
				writeErr(w, http.StatusServiceUnavailable, err)
				return
			}
		}
	}
	if downloading == 0 {
		writeJSON(w, http.StatusOK, map[string]string{"status": "present"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "downloading"})
}

// downloadIntoShared downloads a model once into a shared storage through the
// selected node, or the first online writer for older clients.
func (a *apiHandlers) downloadIntoShared(w http.ResponseWriter, m *store.Model, storage *store.Storage, writerUUID string) {
	started, err := a.deployments().StartSharedDownloadOn(m, storage, writerUUID)
	if err != nil {
		writeUseCaseErr(w, err)
		return
	}
	if started == nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": "present"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "downloading", "writer": started.UUID})
}

type locationRequest struct {
	StorageID uint   `json:"storage_id"`
	NodeUUID  string `json:"node_uuid,omitempty"`
}

func (a *apiHandlers) locationRef(modelID uint, loc locationRequest) (store.FileRef, error) {
	ref := store.FileRef{ModelID: modelID, StorageID: loc.StorageID}
	if strings.TrimSpace(loc.NodeUUID) != "" {
		node, err := a.d.Store.NodeByUUID(strings.TrimSpace(loc.NodeUUID))
		if err != nil {
			return ref, err
		}
		ref.NodeID = node.ID
	}
	if ref.StorageID == 0 {
		return ref, productError(ErrorFieldInvalid, "storage_id is required", map[string]any{"field": "storage_id", "detail": "storage_id is required"})
	}
	return ref, nil
}

// copyModel copies a model's files between two locations.
func (a *apiHandlers) copyModel(w http.ResponseWriter, r *http.Request) {
	if a.d.ModelTransfers == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorModelSyncUnavailable, "model copy is not configured", nil)
		return
	}
	modelID := parseUint(chi.URLParam(r, "id"))
	var req struct {
		Source       locationRequest `json:"source"`
		Target       locationRequest `json:"target"`
		RateLimitKiB *int            `json:"rate_limit_kib_s"`
	}
	if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: 64 << 10}) {
		return
	}
	src, err := a.locationRef(modelID, req.Source)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	dst, err := a.locationRef(modelID, req.Target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if src.StorageID == dst.StorageID {
		storage, err := a.d.Store.StorageByID(src.StorageID)
		if err != nil {
			writeStoreErr(w, r, err)
			return
		}
		if proto.StorageShared(storage.Type) || src.NodeID == dst.NodeID {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "source and target are the same location", map[string]any{"field": "target", "detail": "source and target are the same location"})
			return
		}
	}
	rate := -1
	if req.RateLimitKiB != nil {
		if *req.RateLimitKiB < 0 {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "rate_limit_kib_s must be non-negative", map[string]any{"field": "rate_limit_kib_s", "detail": "rate_limit_kib_s must be non-negative"})
			return
		}
		rate = *req.RateLimitKiB
	}
	mf, err := a.d.ModelTransfers.Copy(r.Context(), modelID, src, dst, rate)
	if err != nil {
		err = deployment.ModelFilePathProductError(err)
		if errors.Is(err, store.ErrStorageDisabled) || errors.Is(err, store.ErrStorageNotWritable) || errors.Is(err, store.ErrNotFound) {
			writeStoreErr(w, r, err)
			return
		}
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"state": mf.State, "acquisition": mf.Acquisition, "message": mf.Message})
}

// evictModelNode removes a model's files from one node: its copy in a local
// storage, or its cache entry of an nfs_cache storage.
func (a *apiHandlers) evictModelNode(w http.ResponseWriter, r *http.Request) {
	modelID := parseUint(chi.URLParam(r, "id"))
	if modelID == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorModelIDInvalid, "invalid model id", nil)
		return
	}
	if _, err := a.d.Store.GetModel(modelID); err != nil {
		writeStoreErr(w, r, err)
		return
	}
	node, err := a.d.Store.NodeByUUID(chi.URLParam(r, "uuid"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, err)
		} else {
			writeErr(w, http.StatusBadRequest, err)
		}
		return
	}
	storage, err := a.localStorageForNode(modelID, node, storageRefFromQuery(r))
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	if !store.NodeFilesDeletable(storage) {
		writeStorageWriteErr(w, r, storage, store.ErrStorageDisabled)
		return
	}
	ref := store.FileRef{ModelID: modelID, StorageID: storage.ID, NodeID: node.ID}
	release, err := a.d.Store.ReserveModelFileDeletion(ref)
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	defer release()
	mf, err := a.d.Store.ModelFileAt(ref)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	q := r.URL.Query()
	resumingRemoval := hasNodeFileRemoval(mf)
	if q.Has("retired_node") || hasCacheDisposition(q) {
		if q.Has("verify_removal_id") {
			writeModelFileChanged(w)
			return
		}
		if err := a.recoverRetiredNodeCache(r, storage, node, mf); err != nil {
			writeSharedModelRemovalError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, store.ModelFileEviction{LogicalBytes: mf.SizeBytes, PhysicalBytes: mf.Downloaded})
		return
	}
	expectedPath := q.Get("expected_path")
	if resumingRemoval && !filepath.IsAbs(expectedPath) && q.Get("expected_root") != "" {
		expectedPath, _ = proto.JoinWithin(q.Get("expected_root"), expectedPath)
	}
	if mf != nil || q.Has("file_id") || q.Has("expected_path") || q.Has("verify_removal_id") {
		if mf == nil || parseUint(q.Get("file_id")) != mf.ID || !q.Has("expected_path") || expectedPath != mf.Path {
			writeModelFileChanged(w)
			return
		}
	}
	var params proto.ModelEvictParams
	registrationOnly := false
	if mf != nil {
		confirmedRoot := q.Get("expected_root")
		params, err = a.modelNodeEvictionParams(storage, node, mf.Path)
		if errors.Is(err, store.ErrStateChanged) {
			// Older local registrations could name an absolute path outside
			// the configured root. The inspection can justify dropping the
			// registration, but it cannot authorize deleting those files.
			registrationOnly = storage.Type == proto.StorageLocal && operatorDirectory(mf) && filepath.IsAbs(mf.Path) && confirmedRoot == ""
			if !registrationOnly {
				writeModelFileChanged(w)
				return
			}
		} else if err != nil {
			writeStoreErr(w, r, err)
			return
		}
		if (confirmedRoot != "" && confirmedRoot != params.ExpectedRoot) || (!filepath.IsAbs(mf.Path) && confirmedRoot == "") {
			writeModelFileChanged(w)
			return
		}
	}
	if resumingRemoval && !q.Has("verify_removal_id") && a.d.Online != nil && !a.d.Online(node.UUID) {
		writeSharedModelRemovalError(w, r, a.attestRetiredCache(r, storage, node, nil, mf))
		return
	}
	if err := a.d.Store.CheckModelFileEviction(ref); err != nil && !(resumingRemoval && errors.Is(err, store.ErrCacheDeletionPending)) {
		var occupied *store.ModelFilePathOccupiedError
		if errors.As(err, &occupied) || errors.Is(err, store.ErrStateChanged) || errors.Is(err, store.ErrSharedStorageBoundary) {
			writeErr(w, http.StatusConflict, deployment.ModelFilePathProductError(err))
		} else if errors.Is(err, store.ErrReferenced) {
			writeModelFileReferenced(w, r, err)
		} else if errors.Is(err, store.ErrCacheDeletionPending) {
			writeStoreErr(w, r, err)
		} else {
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	if mf == nil {
		writeJSON(w, http.StatusOK, store.ModelFileEviction{})
		return
	}
	if q.Has("verify_removal_id") {
		if !resumingRemoval || q.Get("verify_removal_id") != mf.TransferID || registrationOnly {
			writeModelFileChanged(w)
			return
		}
		if a.d.CallNode == nil {
			writeProductError(w, http.StatusServiceUnavailable, ErrorNodeRPCUnavailable, "node RPC is not configured", nil)
			return
		}
		if err := a.verifyNodeStorageCopy(r.Context(), mf, node, params); err != nil {
			writeSharedModelRemovalError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, store.ModelFileEviction{LogicalBytes: mf.SizeBytes, PhysicalBytes: mf.Downloaded})
		return
	}
	if mf.State == proto.MFSyncing && a.d.ModelTransfers != nil {
		if err := a.checkNodeFileRemovalMutation(node.UUID, true); err != nil {
			writeSharedModelRemovalError(w, r, err)
			return
		}
		updated, err := a.d.ModelTransfers.Cancel(r.Context(), modelID, node.UUID)
		if err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		if updated == nil || updated.ID != mf.ID || updated.ModelID != mf.ModelID || updated.NodeID != mf.NodeID ||
			updated.StorageID != mf.StorageID || updated.Path != mf.Path || updated.TransferID != mf.TransferID || updated.State != proto.MFDownloadRequired {
			writeModelFileChanged(w)
			return
		}
		mf = updated
	}
	if a.d.CallNode == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorNodeRPCUnavailable, "node RPC is not configured", nil)
		return
	}
	removal := removeDir
	var observation proto.NodeFileRemovalObservation
	if operatorDirectory(mf) && !resumingRemoval {
		if registrationOnly {
			removal, err = a.operatorDirRemoval(r.Context(), node.UUID, mf.Path, 0, storage.Type == proto.StorageLocal)
			if err != nil {
				writeErr(w, http.StatusConflict, err)
				return
			}
			if removal == removeDir {
				writeModelFileChanged(w)
				return
			}
		} else {
			probe := params
			probe.ObserveStandalone = true
			observed, err := a.observeNodeStorageCopy(r.Context(), node.UUID, probe)
			if err != nil {
				writeSharedModelRemovalError(w, r, err)
				return
			}
			switch observed.Directory {
			case proto.NodeRemovalStandalone:
				observation = observed
			case proto.NodeRemovalMissing:
				removal = dirGone
			case proto.NodeRemovalKeep:
				removal = keepDir
			default:
				writeModelFileChanged(w)
				return
			}
		}
	}
	if removal == removeDir {
		if err := a.removeNodeStorageCopy(r.Context(), storage, mf, node, params, observation); err != nil {
			writeSharedModelRemovalError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, store.ModelFileEviction{LogicalBytes: mf.SizeBytes, PhysicalBytes: mf.Downloaded})
		return
	}
	result, err := a.d.Store.EvictConfirmedModelFile(ref, mf)
	if errors.Is(err, store.ErrStateChanged) {
		writeModelFileChanged(w)
		return
	}
	if err != nil {
		if errors.Is(err, store.ErrReferenced) {
			writeModelFileReferenced(w, r, err)
		} else if errors.Is(err, store.ErrCacheDeletionPending) {
			writeStoreErr(w, r, err)
		} else {
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, dto.ModelFileEviction{LogicalBytes: result.LogicalBytes, PhysicalBytes: result.PhysicalBytes, FilesKept: removal == keepDir})
}

// deleteModelInStorage removes a model from a shared storage: the one copy
// every node reads, and, for nfs_cache, every node's cache of it. Another
// gpuworks using the same storage is warned about and needs force.
func (a *apiHandlers) deleteModelInStorage(w http.ResponseWriter, r *http.Request) {
	modelID := parseUint(chi.URLParam(r, "id"))
	storage, err := a.d.Store.StorageByID(parseUint(chi.URLParam(r, "storage_id")))
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	if !proto.StorageShared(storage.Type) {
		writeProductError(w, http.StatusBadRequest, ErrorStorageTypeInvalid, "a local storage's files are deleted per node", nil)
		return
	}
	ref := store.FileRef{ModelID: modelID, StorageID: storage.ID}
	initial, err := a.d.Store.ModelFileAt(ref)
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	if r.URL.Query().Has("retired_node") || r.URL.Query().Has("removal_id") || hasCacheDisposition(r.URL.Query()) {
		a.verifyPendingModelRemoval(w, r, storage, initial, true)
		return
	}
	if initial.State == proto.MFDeleting {
		if _, err := a.sharedModelRemovalNode(storage, initial); err != nil {
			a.verifyPendingModelRemoval(w, r, storage, initial, false)
			return
		}
	}
	if err := a.d.Store.StorageAcceptsWrites(storage); err != nil {
		writeStorageWriteErr(w, r, storage, err)
		return
	}
	if !writeModelStorageEvictionCheck(w, r, a.d.Store.CheckModelFilesInStorage(modelID, storage.ID)) {
		return
	}
	force := r.URL.Query().Get("force") == "1" || strings.EqualFold(r.URL.Query().Get("force"), "true")
	peers, err := a.storagePeers(r.Context(), storage, false)
	if err != nil {
		a.writeStoragePeersErr(w, err)
		return
	}
	var inUse []map[string]any
	for _, peer := range peers {
		if peer.Fresh {
			inUse = append(inUse, map[string]any{"id": peer.ID, "name": peer.Name, "last_seen_seconds": peer.LastSeenSeconds})
		}
	}
	if len(inUse) > 0 && !force {
		writeProductError(w, http.StatusConflict, ErrorStorageSharedByOtherControlPlanes,
			"other gpuworks installations use this storage; delete with force to remove the files anyway",
			map[string]any{"control_planes": inUse, "storage": storage.Name})
		return
	}
	release, err := a.d.Store.ReserveModelFileDeletion(ref)
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	defer release()
	if err := a.checkModelStorageRevision(storage); err != nil {
		if errors.Is(err, store.ErrStateChanged) {
			writeModelFileChanged(w)
		} else {
			writeStoreErr(w, r, err)
		}
		return
	}
	// Read the authoritative row and caches after the peer probe. The
	// reservation prevents a transfer from adding a cache during deletion.
	files, err := a.d.Store.ModelFilesForStorageEviction(modelID, storage.ID)
	if !writeModelStorageEvictionCheck(w, r, err) {
		return
	}
	var row *store.ModelFile
	for i := range files {
		if files[i].NodeID == 0 {
			row = &files[i]
			break
		}
	}
	if row == nil {
		writeStoreErr(w, r, store.ErrNotFound)
		return
	}
	writer, err := a.sharedModelRemovalNode(storage, row)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	var removal dirRemoval
	if err := a.removeSharedModel(r.Context(), storage, row, writer, files, &removal); err != nil {
		writeSharedModelRemovalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.StorageModelDeleted{Deleted: row.Path, SizeBytes: row.SizeBytes, FilesKept: removal == keepDir})
}

func writeSharedModelRemovalError(w http.ResponseWriter, r *http.Request, err error) {
	var rpc *proto.RPCError
	if errors.As(err, &rpc) && rpc.Code == proto.ErrorModelFileChanged {
		writeProductError(w, http.StatusConflict, messages.ErrorModelFileChanged, rpc.Message, rpc.Params)
	} else if errors.Is(err, store.ErrStateChanged) {
		writeModelFileChanged(w)
	} else if errors.Is(err, store.ErrReferenced) {
		writeModelFileReferenced(w, r, err)
	} else {
		writeErr(w, http.StatusConflict, err)
	}
}
