package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/modelmeta"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

func init() {
	for route, cases := range modelAuditCases {
		auditCases[route] = cases
	}
}

func modelObject(m *store.Model) auditCaseObject {
	return auditCaseObject{kind: "model", id: strconv.FormatUint(uint64(m.ID), 10), name: m.DisplayName()}
}

func modelIDFromResponse(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		ID uint `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.ID == 0 {
		t.Fatalf("read created model id from %s: %v", rec.Body, err)
	}
	return strconv.FormatUint(uint64(body.ID), 10)
}

func addAuditModel(t *testing.T, st *store.Store, source, sourceID, name string) *store.Model {
	t.Helper()
	m, err := st.RegisterModel(&store.Model{Source: source, SourceID: sourceID, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func addAuditNodeForModels(t *testing.T, st *store.Store, name string) *store.Node {
	t.Helper()
	n, _, err := st.CreateNodePending(name, "agent_dial", "https://cp.example.com", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeState(n.UUID, store.NodeStateOnline); err != nil {
		t.Fatal(err)
	}
	return n
}

func localInspectCallNode(path, revision string, sizeBytes int64) func(context.Context, string, string, any) (json.RawMessage, error) {
	return func(_ context.Context, _, method string, _ any) (json.RawMessage, error) {
		switch method {
		case proto.RPCModelInspectDir:
			raw, _ := json.Marshal(modelmetadata.DirInspection{
				Path:      path,
				SizeBytes: sizeBytes,
				Revision:  revision,
				Report: modelmetadata.Report{
					Entries: []modelmetadata.Entry{{
						Path:   ".",
						Format: "transformers",
						Files:  []string{"config.json", "model.safetensors"},
						Tasks:  []string{"chat"},
					}},
					ConfigRaw: urlModelConfig,
					README:    "# " + auditSentinel,
					Tasks:     []string{"chat"},
				},
			})
			return raw, nil
		default:
			return nil, fmt.Errorf("unexpected RPC %s", method)
		}
	}
}

type auditFakeModelTransfers struct{}

func (auditFakeModelTransfers) Sync(_ context.Context, modelID uint, _, _ string, _ int) (*store.ModelFile, error) {
	return &store.ModelFile{ModelID: modelID, State: proto.MFSyncing, TransferID: "tx-sync"}, nil
}
func (auditFakeModelTransfers) Probe(_ context.Context, _ uint, _, _ string) error { return nil }
func (auditFakeModelTransfers) Cancel(_ context.Context, modelID uint, _ string) (*store.ModelFile, error) {
	return &store.ModelFile{ModelID: modelID, State: proto.MFDownloadRequired, TransferID: "tx-sync"}, nil
}
func (auditFakeModelTransfers) Copy(_ context.Context, modelID uint, _, _ store.FileRef, _ int) (*store.ModelFile, error) {
	return &store.ModelFile{ModelID: modelID, State: proto.MFPending, Acquisition: proto.ModelAcquireCopy}, nil
}
func (auditFakeModelTransfers) RetryCacheCopy(_ context.Context, _ store.FileRef) error { return nil }

var modelAuditCases = map[string][]auditCase{
	"POST /api/v1/models": {{
		objectID: modelIDFromResponse,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			rig.deps.FetchModelMeta = func(_ context.Context, _, _, _, _ string, _ []string) (*modelmeta.Meta, error) {
				return &modelmeta.Meta{Arch: "Qwen3ForCausalLM", WeightBytes: 1 << 30}, nil
			}
			rig.h = Router(rig.deps)
			body := fmt.Sprintf(`{"source":"huggingface","source_id":"Qwen/Qwen3-8B","name":"qwen-8b","browser_metadata":true,"readme":%q}`, auditSentinel)
			return "/api/v1/models", body, auditCaseObject{kind: "model", name: "qwen-8b"}
		},
	}},
	"POST /api/v1/models/batch-delete": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-Batch", "qwen-batch")
			return "/api/v1/models/batch-delete", fmt.Sprintf(`{"ids":[%d]}`, m.ID), modelObject(m)
		},
	}},
	"POST /api/v1/models/local": {{
		objectID: modelIDFromResponse,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNodeForModels(t, rig.st, "local-model-node")
			rig.deps.CallNode = localInspectCallNode("/models/qwen-local", "", 2048)
			rig.h = Router(rig.deps)
			body := fmt.Sprintf(`{"node_uuid":%q,"path":"/models/qwen-local","source_id":"Qwen/Qwen3-Local","name":"qwen-local"}`, n.UUID)
			return "/api/v1/models/local", body, auditCaseObject{kind: "model", name: "qwen-local"}
		},
	}},
	"POST /api/v1/models/local/preview": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNodeForModels(t, rig.st, "preview-local-node")
			rig.deps.CallNode = localInspectCallNode("/models/"+auditSentinel, "", 2048)
			rig.h = Router(rig.deps)
			body := fmt.Sprintf(`{"node_uuid":%q,"path":"/models/%s"}`, n.UUID, auditSentinel)
			return "/api/v1/models/local/preview", body, auditCaseObject{kind: "node", id: n.UUID, name: n.Name}
		},
	}},
	"POST /api/v1/models/preview-url": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			dirURL := urlModelDirectory(t)
			rig.deps.Outside.AllowPrivateHosts = []string{"127.0.0.1"}
			rig.h = Router(rig.deps)
			return "/api/v1/models/preview-url", fmt.Sprintf(`{"url":%q}`, dirURL), auditCaseObject{}
		},
	}},
	"POST /api/v1/models/quick-register": {{
		objectID: modelIDFromResponse,
		request: func(t *testing.T, _ *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/models/quick-register", `{"source":"huggingface","source_id":"Qwen/Qwen3-Quick","name":"qwen-quick"}`, auditCaseObject{kind: "model", name: "qwen-quick"}
		},
	}},
	"POST /api/v1/models/register-url": {{
		objectID: modelIDFromResponse,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			dirURL := urlModelDirectory(t)
			rig.deps.Outside.AllowPrivateHosts = []string{"127.0.0.1"}
			rig.h = Router(rig.deps)
			return "/api/v1/models/register-url", fmt.Sprintf(`{"source_url":%q,"source_id":"Qwen/Qwen3-URL","name":"qwen-url"}`, dirURL), auditCaseObject{kind: "model", name: "qwen-url"}
		},
	}},
	"DELETE /api/v1/models/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-Del", "qwen-del")
			return fmt.Sprintf("/api/v1/models/%d", m.ID), "", modelObject(m)
		},
	}},
	"PATCH /api/v1/models/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "local", "old-dir", "qwen-patch")
			return fmt.Sprintf("/api/v1/models/%d", m.ID), `{"source_id":"Qwen/Qwen3-Renamed"}`, modelObject(m)
		},
	}},
	"POST /api/v1/models/{id}/copy": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-Copy", "qwen-copy")
			n1 := addAuditNodeForModels(t, rig.st, "copy-src")
			n2 := addAuditNodeForModels(t, rig.st, "copy-dst")
			rig.deps.ModelTransfers = auditFakeModelTransfers{}
			rig.h = Router(rig.deps)
			sid := rig.st.DefaultLocalStorageID()
			body := fmt.Sprintf(`{"source":{"storage_id":%d,"node_uuid":%q},"target":{"storage_id":%d,"node_uuid":%q}}`, sid, n1.UUID, sid, n2.UUID)
			return fmt.Sprintf("/api/v1/models/%d/copy", m.ID), body, modelObject(m)
		},
	}},
	"POST /api/v1/models/{id}/download": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-DL", "qwen-dl")
			n := addAuditNodeForModels(t, rig.st, "dl-node")
			body := fmt.Sprintf(`{"node_uuid":%q}`, n.UUID)
			return fmt.Sprintf("/api/v1/models/%d/download", m.ID), body, modelObject(m)
		},
	}},
	"POST /api/v1/models/{id}/download/cancel": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-Cancel", "qwen-cancel")
			n := addAuditNodeForModels(t, rig.st, "cancel-node")
			if _, err := rig.st.PrepareModelDownload(store.FileRef{ModelID: m.ID, StorageID: rig.st.DefaultLocalStorageID(), NodeID: n.ID}, "qwen-cancel"); err != nil {
				t.Fatal(err)
			}
			body := fmt.Sprintf(`{"node_uuid":%q}`, n.UUID)
			return fmt.Sprintf("/api/v1/models/%d/download/cancel", m.ID), body, modelObject(m)
		},
	}},
	"PATCH /api/v1/models/{id}/inference-config": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-Cfg", "qwen-cfg")
			body := `{"operations":[{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"sync"}],"input_modalities":["text"]}`
			return fmt.Sprintf("/api/v1/models/%d/inference-config", m.ID), body, modelObject(m)
		},
	}},
	"POST /api/v1/models/{id}/metadata/refresh": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-Meta", "qwen-meta")
			body := fmt.Sprintf(`{"browser_metadata":true,"readme":%q,"weight_bytes":4096}`, auditSentinel)
			return fmt.Sprintf("/api/v1/models/%d/metadata/refresh", m.ID), body, modelObject(m)
		},
	}},
	"DELETE /api/v1/models/{id}/nodes/{uuid}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "local", "Qwen/Qwen3-Evict", "qwen-evict")
			n := addAuditNodeForModels(t, rig.st, "evict-node")
			sid := rig.st.DefaultLocalStorageID()
			if err := rig.st.DB().Model(&store.Storage{}).Where("id = ?", sid).Update("path", "/var/lib/gpuworks/models").Error; err != nil {
				t.Fatal(err)
			}
			if err := rig.st.DB().Create(&store.StorageNodeState{StorageID: sid, NodeID: n.ID, Path: "/var/lib/gpuworks/models", State: proto.StorageStateReady, Writable: true}).Error; err != nil {
				t.Fatal(err)
			}
			mf, err := rig.st.RegisterModelFile(store.FileRef{ModelID: m.ID, StorageID: sid, NodeID: n.ID}, "/var/lib/gpuworks/models/qwen-evict", 4096)
			if err != nil {
				t.Fatal(err)
			}
			rig.deps.Online = func(string) bool { return true }
			rig.deps.NodeCaps = func(string) []string {
				return []string{proto.CapNodeFileRemovalPrepare, proto.CapNodeFileRemovalMount, proto.CapNodeFileRemovalBoundRetry}
			}
			rig.deps.CallNode = func(_ context.Context, _, method string, _ any) (json.RawMessage, error) {
				if method == proto.RPCNodeFileRemovalPrepare {
					raw, _ := json.Marshal(proto.NodeFileRemovalObservation{
						Identity:  strings.Repeat("a", 64),
						Mount:     "mnt-1",
						Directory: proto.NodeRemovalKeep,
					})
					return raw, nil
				}
				return nil, fmt.Errorf("unexpected RPC %s", method)
			}
			rig.h = Router(rig.deps)
			path := fmt.Sprintf("/api/v1/models/%d/nodes/%s?file_id=%d&expected_path=%s&expected_root=/var/lib/gpuworks/models", m.ID, n.UUID, mf.ID, mf.Path)
			return path, "", modelObject(m)
		},
	}},
	"POST /api/v1/models/{id}/nodes/{uuid}/cache/retry": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-CacheRetry", "qwen-cache-retry")
			n := addAuditNodeForModels(t, rig.st, "cache-retry-node")
			sid := rig.st.DefaultLocalStorageID()
			if _, err := rig.st.UpsertModelFile(&store.ModelFile{ModelID: m.ID, StorageID: sid, NodeID: n.ID, Path: "qwen", State: proto.MFDownloadRequired}); err != nil {
				t.Fatal(err)
			}
			rig.deps.ModelTransfers = auditFakeModelTransfers{}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/models/%d/nodes/%s/cache/retry", m.ID, n.UUID), fmt.Sprintf(`{"storage_id":%d}`, sid), modelObject(m)
		},
	}},
	"POST /api/v1/models/{id}/nodes/{uuid}/sync": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-Sync", "qwen-sync")
			n := addAuditNodeForModels(t, rig.st, "sync-node")
			rig.deps.ModelTransfers = auditFakeModelTransfers{}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/models/%d/nodes/%s/sync", m.ID, n.UUID), `{}`, modelObject(m)
		},
	}},
	"POST /api/v1/models/{id}/nodes/{uuid}/sync/cancel": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-SyncCancel", "qwen-sync-cancel")
			n := addAuditNodeForModels(t, rig.st, "sync-cancel-node")
			rig.deps.ModelTransfers = auditFakeModelTransfers{}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/models/%d/nodes/%s/sync/cancel", m.ID, n.UUID), "", modelObject(m)
		},
	}},
	"POST /api/v1/models/{id}/nodes/{uuid}/sync/probe": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-SyncProbe", "qwen-sync-probe")
			src := addAuditNodeForModels(t, rig.st, "probe-src")
			dst := addAuditNodeForModels(t, rig.st, "probe-dst")
			rig.deps.ModelTransfers = auditFakeModelTransfers{}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/models/%d/nodes/%s/sync/probe", m.ID, dst.UUID), fmt.Sprintf(`{"source_node":%q}`, src.UUID), modelObject(m)
		},
	}},
	"POST /api/v1/models/{id}/register-path": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditModel(t, rig.st, "huggingface", "Qwen/Qwen3-RegPath", "qwen-reg-path")
			n := addAuditNodeForModels(t, rig.st, "reg-path-node")
			rig.deps.CallNode = localInspectCallNode("/models/qwen-reg-path", "4d58a7b524cd0a41f80a7fbb6a5b22f2fca1e3c9", 4096)
			rig.h = Router(rig.deps)
			body := fmt.Sprintf(`{"node_uuid":%q,"path":"/models/qwen-reg-path"}`, n.UUID)
			return fmt.Sprintf("/api/v1/models/%d/register-path", m.ID), body, modelObject(m)
		},
	}},
	"DELETE /api/v1/models/{id}/storages/{storage_id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			if _, err := rig.st.EnsureControlPlaneIdentity(); err != nil {
				t.Fatal(err)
			}
			m := addAuditModel(t, rig.st, "local", "Qwen/Qwen3-SharedDel", "qwen-shared-del")
			n := addAuditNodeForModels(t, rig.st, "shared-del-node")
			st, err := rig.st.CreateStorage(&store.Storage{Name: "nfs-shared", Type: proto.StorageNFS, Path: "/mnt/nfs", Export: "10.0.0.1:/export", AllNodes: true, Enabled: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := rig.st.DB().Create(&store.StorageNodeState{StorageID: st.ID, NodeID: n.ID, Path: "/mnt/nfs", State: proto.StorageStateReady, Writable: true}).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := rig.st.UpsertModelFile(&store.ModelFile{
				ModelID: m.ID, StorageID: st.ID, NodeID: 0, Path: "qwen-shared-del",
				State: proto.MFRegistered, Acquisition: proto.ModelAcquireRegistered, SizeBytes: 4096,
			}); err != nil {
				t.Fatal(err)
			}
			rig.deps.Online = func(uuid string) bool { return uuid == n.UUID }
			rig.deps.NodeCaps = func(string) []string { return []string{proto.CapStorageRemoveConfirmed, proto.CapStorageRemovalTarget} }
			rig.deps.CallNode = func(_ context.Context, _, method string, params any) (json.RawMessage, error) {
				switch method {
				case proto.RPCStoragePeers:
					return json.RawMessage(`{"peers":[]}`), nil
				case proto.RPCStorageRemovalPrepare:
					p := params.(proto.ConfirmedStorageRemoveParams)
					raw, _ := json.Marshal(proto.StorageRemovalObservation{Mount: strings.Repeat("b", 64), RemovalID: p.RemovalID})
					return raw, nil
				case proto.RPCModelInspectDir:
					return nil, proto.ErrPathNotFound
				default:
					return nil, fmt.Errorf("unexpected RPC %s", method)
				}
			}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/models/%d/storages/%d", m.ID, st.ID), "", modelObject(m)
		},
	}},
}

// TestModelBatchDeleteAuditSemantics verifies ADR 0104 batch audit rules:
// partial failure emits ok for deleted items, refused with product code for
// failed items, nothing for not_found, and marks unchanged when 0 events emit.
func TestModelBatchDeleteAuditSemantics(t *testing.T) {
	st, mem := auditedStore(t)
	rig := newTokenRigOn(t, st)
	deletable := addAuditModel(t, st, "huggingface", "Qwen/Batch-OK", "batch-ok")
	inUse := addAuditModel(t, st, "huggingface", "Qwen/Batch-Busy", "batch-busy")
	dep := &store.Deployment{TenantID: store.DefaultTenantID, Name: "busy-dep", ServedName: "busy-dep", ModelID: inUse.ID, Engine: "vllm", State: store.DeployActive}
	if err := st.DB().Create(dep).Error; err != nil {
		t.Fatal(err)
	}

	// Partial failure: 1 deleted, 1 refused (MODEL_IN_USE), 1 not_found (99999).
	had := len(mem.Events())
	rec := rig.do(rig.session, http.MethodPost, "/api/v1/models/batch-delete",
		fmt.Sprintf(`{"ids":[%d,%d,99999]}`, deletable.ID, inUse.ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("partial batch delete = %d %s", rec.Code, rec.Body)
	}
	events := mem.Events()[had:]
	if len(events) != 2 {
		t.Fatalf("partial batch delete left %d events, want 2: %+v", len(events), events)
	}
	if events[0].Result != auditlog.ResultOK || events[0].ObjectID != strconv.FormatUint(uint64(deletable.ID), 10) {
		t.Errorf("first event = %+v, want ok for %d", events[0], deletable.ID)
	}
	if events[1].Result != auditlog.ResultRefused || events[1].Code != ErrorModelInUse || events[1].ObjectID != strconv.FormatUint(uint64(inUse.ID), 10) {
		t.Errorf("second event = %+v, want refused MODEL_IN_USE for %d", events[1], inUse.ID)
	}
	if n := unreported(st); n != 0 {
		t.Errorf("unreported = %d, want 0", n)
	}

	// All refused (0 deleted + 1 MODEL_IN_USE): emits 1 refused, 0 unreported.
	had = len(mem.Events())
	rec = rig.do(rig.session, http.MethodPost, "/api/v1/models/batch-delete", fmt.Sprintf(`{"ids":[%d]}`, inUse.ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("all refused batch delete = %d %s", rec.Code, rec.Body)
	}
	if got := mem.Events()[had:]; len(got) != 1 || got[0].Result != auditlog.ResultRefused || got[0].Code != ErrorModelInUse {
		t.Errorf("all refused left %+v, want 1 refused MODEL_IN_USE", got)
	}
	if n := unreported(st); n != 0 {
		t.Errorf("unreported after all refused = %d, want 0", n)
	}

	// All not_found -> 0 events, marked unchanged, 0 unreported.
	had = len(mem.Events())
	rec = rig.do(rig.session, http.MethodPost, "/api/v1/models/batch-delete", `{"ids":[88888,99999]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("all not_found batch delete = %d %s", rec.Code, rec.Body)
	}
	if got := mem.Events()[had:]; len(got) != 0 {
		t.Errorf("all not_found left %d events, want 0: %+v", len(got), got)
	}
	if n := unreported(st); n != 0 {
		t.Errorf("unreported after all not_found = %d, want 0", n)
	}
}

// TestModelAuditUnchangedNoOps verifies idempotent / no-op model routes mark
// unchanged without emitting phantom audit events or unreported counters, and
// URL previews strip embedded userinfo/query tokens from audit columns.
func TestModelAuditUnchangedNoOps(t *testing.T) {
	st, mem := auditedStore(t)
	rig := newTokenRigOn(t, st)
	m := addAuditModel(t, st, "local", "org/same", "same-model")
	pub := addAuditModel(t, st, "huggingface", "Qwen/Same-Quick", "same-quick")
	n := addAuditNodeForModels(t, st, "noop-node")
	sid := st.DefaultLocalStorageID()
	if _, err := st.UpsertModelFile(&store.ModelFile{ModelID: pub.ID, StorageID: sid, NodeID: n.ID, Path: "same", State: proto.MFPresent}); err != nil {
		t.Fatal(err)
	}
	canceling := addAuditModel(t, st, "huggingface", "Qwen/Already-Canceled", "already-canceled")
	if _, err := st.UpsertModelFile(&store.ModelFile{
		ModelID: canceling.ID, StorageID: sid, NodeID: n.ID, Path: "canceled",
		State: proto.MFCanceled, Acquisition: proto.ModelAcquireDownload, TransferID: auth.NewUUID(),
	}); err != nil {
		t.Fatal(err)
	}

	// First set inference config once, then repeat identically.
	cfgBody := `{"operations":[{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"sync"}],"input_modalities":["text"]}`
	if rec := rig.do(rig.session, http.MethodPatch, fmt.Sprintf("/api/v1/models/%d/inference-config", m.ID), cfgBody); rec.Code != http.StatusOK {
		t.Fatalf("initial inference-config = %d %s", rec.Code, rec.Body)
	}

	for _, c := range []struct {
		name, method, path, body string
	}{
		{"quick-register existing", http.MethodPost, "/api/v1/models/quick-register", `{"source":"huggingface","source_id":"Qwen/Same-Quick","name":"same-quick"}`},
		{"patch same source_id", http.MethodPatch, fmt.Sprintf("/api/v1/models/%d", m.ID), `{"source_id":"org/same"}`},
		{"patch same inference-config", http.MethodPatch, fmt.Sprintf("/api/v1/models/%d/inference-config", m.ID), cfgBody},
		{"download already present", http.MethodPost, fmt.Sprintf("/api/v1/models/%d/download", pub.ID), fmt.Sprintf(`{"node_uuid":%q}`, n.UUID)},
		{"cancel already canceled", http.MethodPost, fmt.Sprintf("/api/v1/models/%d/download/cancel", canceling.ID), fmt.Sprintf(`{"node_uuid":%q}`, n.UUID)},
		{"evict absent node copy", http.MethodDelete, fmt.Sprintf("/api/v1/models/%d/nodes/%s", m.ID, n.UUID), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			had, missed := len(mem.Events()), unreported(st)
			rec := rig.do(rig.session, c.method, c.path, c.body)
			if rec.Code < 200 || rec.Code > 299 {
				t.Fatalf("status = %d %s", rec.Code, rec.Body)
			}
			if got := mem.Events()[had:]; len(got) != 0 {
				t.Errorf("no-op left %d events, want 0: %+v", len(got), got)
			}
			if got := unreported(st) - missed; got != 0 {
				t.Errorf("unreported grew by %d, want 0", got)
			}
		})
	}

	// Model URL preview with query token must never leak token into audit event.
	dirURL := urlModelDirectory(t)
	rig.deps.Outside.AllowPrivateHosts = []string{"127.0.0.1"}
	rig.h = Router(rig.deps)
	secretToken := "hf-secret-query-token-xyz"
	had := len(mem.Events())
	rec := rig.do(rig.session, http.MethodPost, "/api/v1/models/preview-url",
		fmt.Sprintf(`{"url":%q}`, dirURL+"?token="+secretToken))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview-url = %d %s", rec.Code, rec.Body)
	}
	got := mem.Events()[had:]
	if len(got) != 1 {
		t.Fatalf("preview-url left %d events, want 1", len(got))
	}
	if strings.Contains(got[0].ObjectName, secretToken) || strings.Contains(got[0].ObjectID, secretToken) || strings.Contains(got[0].Code, secretToken) {
		t.Errorf("preview-url audit event leaked query token: %+v", got[0])
	}
}

// The selected node can leave after it has supplied a valid preview.
// A successful inspection must retain that node's audit identity.
func TestLocalModelPreviewAuditsInspectedNodeAfterRemoval(t *testing.T) {
	st, mem := auditedStore(t)
	rig := newTokenRigOn(t, st)
	node := addAuditNodeForModels(t, st, "preview-source")
	const path = "/models/preview"
	inspect := localInspectCallNode(path, "", 2048)
	rig.deps.CallNode = func(ctx context.Context, uuid, method string, params any) (json.RawMessage, error) {
		report, err := inspect(ctx, uuid, method, params)
		if method == proto.RPCModelInspectDir && err == nil {
			if err := st.DeleteNode(uuid); err != nil {
				t.Fatal(err)
			}
		}
		return report, err
	}
	rig.h = Router(rig.deps)
	body := fmt.Sprintf("{\"node_uuid\":%q,\"path\":%q}", node.UUID, path)
	before := len(mem.Events())
	res := rig.do(rig.session, http.MethodPost, "/api/v1/models/local/preview", body)
	events := mem.Events()[before:]
	if res.Code != http.StatusOK || len(events) != 1 || events[0].Result != auditlog.ResultOK || events[0].ObjectID != node.UUID || events[0].ObjectName != node.Name {
		t.Fatalf("preview status %d, events: %+v", res.Code, events)
	}
}
