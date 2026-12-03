package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Registering a directory an app wrote as a model (the platform API's
// models, ADR 0120): the console's register-path flow - the node reads the
// directory as exactly one complete model and returns its metadata, the
// model row is built from it - for a directory below an app's data
// directory, which the node checks the directory stays inside (symbolic
// links resolved), on the storage the app's data lives on.

// LocalModelDir is one directory to register as a local model.
type LocalModelDir struct {
	NodeUUID string
	// HostPath is the directory on the node; Within the host directory it
	// must stay inside.
	HostPath string
	Within   string
	// StorageID is the storage the row belongs to; Shared says it is a
	// shared storage, whose one row holds RelPath (storage-relative).
	StorageID uint
	Shared    bool
	RelPath   string
	Name      string
	SourceID  string
	// Description is the model's README when the directory holds none.
	Description string
}

// ErrLocalModelUnavailable: the node could not be asked about the
// directory (no node RPC, the node is not connected).
var ErrLocalModelUnavailable = errors.New("the node could not be asked about the directory")

// LocalModelRefusedError: the node refused the directory as a model.
type LocalModelRefusedError struct{ Detail string }

func (e *LocalModelRefusedError) Error() string { return e.Detail }

// RegisterLocalModelDir registers d as a local model through the node's
// register-path RPC and store.RegisterLocalModel, as POST /models/local
// does, and returns the model.
func RegisterLocalModelDir(ctx context.Context, st *store.Store, call func(context.Context, string, string, any) (json.RawMessage, error), d LocalModelDir) (*store.Model, error) {
	if call == nil {
		return nil, ErrLocalModelUnavailable
	}
	node, err := st.NodeByUUID(d.NodeUUID)
	if err != nil {
		return nil, err
	}
	params := map[string]any{"path": d.HostPath, "inspect_metadata": true, "within": d.Within}
	if d.Shared {
		// The node reads a shared storage under its mount guard.
		params["storage_id"] = d.StorageID
	}
	raw, err := call(ctx, d.NodeUUID, proto.RPCRegisterPath, params)
	if err != nil {
		return nil, &LocalModelRefusedError{Detail: err.Error()}
	}
	var reg registerPathResponse
	if err := json.Unmarshal(raw, &reg); err != nil {
		return nil, err
	}
	if err := validateModelMetadata(reg.Metadata); err != nil {
		return nil, &LocalModelRefusedError{Detail: err.Error()}
	}
	h := &apiHandlers{d: Deps{Store: st, CallNode: call}}
	dir, err := h.modelDirFromMetadata(ctx, d.NodeUUID, reg.Path, reg.Metadata)
	if err != nil {
		return nil, err
	}
	entity := dir.model("local", d.SourceID, "local", d.Name, reg.SizeBytes)
	if strings.TrimSpace(entity.README) == "" {
		entity.README = d.Description
	}
	ref, path := store.FileRef{StorageID: d.StorageID, NodeID: node.ID}, reg.Path
	if d.Shared {
		ref.NodeID, path = 0, d.RelPath
	}
	m, _, err := st.RegisterLocalModel(entity, ref, path, reg.SizeBytes)
	return m, err
}
