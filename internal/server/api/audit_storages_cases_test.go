package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func init() {
	maps.Copy(auditCases, storageAuditCases)
}

func storageObject(s *store.Storage) auditCaseObject {
	return auditCaseObject{kind: "storage", id: fmt.Sprint(s.ID), name: s.Name}
}

func seedAuditStorageNode(t *testing.T, st *store.Store, name string) *store.Node {
	t.Helper()
	n, err := st.RegisterNode(name, store.HashToken(name+"-tok"), name)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeState(n.UUID, store.NodeStateOnline); err != nil {
		t.Fatal(err)
	}
	return n
}

func seedAuditSharedStorage(t *testing.T, st *store.Store, name, typ string, node *store.Node, mountOpts string) *store.Storage {
	t.Helper()
	row, err := st.CreateStorage(&store.Storage{
		Name: name, Type: typ, Enabled: true, AllNodes: true,
		Path: "/mnt/" + name, Export: "nas.example:/" + name, MountOptions: mountOpts,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if node != nil {
		if err := st.ApplyStorageStatus(node.ID, proto.StorageStatusReport{
			Storages: []proto.StorageStatus{{
				ID: row.ID, State: proto.StorageStateReady, Path: row.Path, Writable: true, MountOptions: "rw,noatime",
			}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	return row
}

func wireAuditStorageFiles(t *testing.T, rig *tokenRig) (*store.Storage, *store.Node, *fakeStorageStreams) {
	t.Helper()
	node := seedAuditStorageNode(t, rig.st, "storage-node")
	row := seedAuditSharedStorage(t, rig.st, "shared-files", proto.StorageNFS, node, "vers=4.1")
	streams := &fakeStorageStreams{
		attached: map[string]bool{node.UUID: true},
		online:   func(uuid string) bool { return uuid == node.UUID },
		upload: func(_ context.Context, _ string, _ proto.StreamHeader, body io.Reader) (proto.StorageFilesStatus, error) {
			n, _ := io.Copy(io.Discard, body)
			return proto.StorageFilesStatus{State: proto.StorageFilesDone, Bytes: n, Files: 1}, nil
		},
		download: func(_ context.Context, _ string, _ proto.StreamHeader) (proto.StorageDownloadHead, io.ReadCloser, error) {
			return proto.StorageDownloadHead{Name: "weights.bin", Size: 5}, io.NopCloser(strings.NewReader("hello")), nil
		},
	}
	rig.deps.Online = func(uuid string) bool { return uuid == node.UUID }
	rig.deps.NodeCaps = func(string) []string { return []string{proto.CapStorageFiles, proto.CapStorageRemount} }
	rig.deps.NodeStreams = streams
	rig.deps.CallNode = func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
		switch method {
		case proto.RPCStorageFilesMkdir, proto.RPCStorageFilesRename, proto.RPCStorageFilesDelete:
			return json.RawMessage(`{}`), nil
		default:
			return nil, fmt.Errorf("unexpected RPC %s", method)
		}
	}
	rig.h = Router(rig.deps)
	return row, node, streams
}

var storageAuditCases = map[string][]auditCase{
	"POST /api/v1/storages": {{
		objectID: auditJSONID("id"),
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/storages", `{"name":"local-fast","type":"local","path":"/data/models","all_nodes":true}`,
				auditCaseObject{kind: "storage", name: "local-fast"}
		},
	}},
	"POST /api/v1/storages/probe": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			node := seedAuditStorageNode(t, rig.st, "probe-snode")
			rig.deps.Online = func(uuid string) bool { return uuid == node.UUID }
			rig.deps.CallNode = func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
				if method == proto.RPCStorageProbe {
					return json.Marshal(proto.StorageProbeResult{OK: true, Writable: true, TotalBytes: 1 << 30, AvailableBytes: 1 << 29})
				}
				return nil, fmt.Errorf("unexpected RPC %s", method)
			}
			rig.h = Router(rig.deps)
			return "/api/v1/storages/probe",
				fmt.Sprintf(`{"type":"nfs","export":"nas.example:/models","path":"/mnt/probe","mount_options":"vers=4.1","node_uuid":%q}`, node.UUID),
				auditCaseObject{}
		},
	}},
	"PATCH /api/v1/storages/settings": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			if _, err := rig.st.EnsureControlPlaneIdentity(); err != nil {
				t.Fatal(err)
			}
			return "/api/v1/storages/settings", `{"control_plane_name":"site-east"}`,
				auditCaseObject{kind: "setting", id: string(store.SettingControlPlane), name: string(store.SettingControlPlane)}
		},
	}},
	"DELETE /api/v1/storages/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			row, err := rig.st.CreateStorage(&store.Storage{Name: "del-local", Type: proto.StorageLocal, Enabled: true, AllNodes: true, Path: "/data/del"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("/api/v1/storages/%d", row.ID), "", storageObject(row)
		},
	}},
	"PATCH /api/v1/storages/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			row, err := rig.st.CreateStorage(&store.Storage{Name: "edit-local", Type: proto.StorageLocal, Enabled: true, AllNodes: true, Path: "/data/edit"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("/api/v1/storages/%d", row.ID), `{"name":"edit-local-2"}`,
				auditCaseObject{kind: "storage", id: fmt.Sprint(row.ID), name: "edit-local-2"}
		},
	}},
	"DELETE /api/v1/storages/{id}/cache": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			node := seedAuditStorageNode(t, rig.st, "cache-node")
			row := seedAuditSharedStorage(t, rig.st, "nfs-cache-1", proto.StorageNFSCache, node, "")
			rig.deps.Online = func(uuid string) bool { return uuid == node.UUID }
			rig.deps.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
				return json.RawMessage(`{}`), nil
			}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/storages/%d/cache", row.ID), "", storageObject(row)
		},
	}},
	"POST /api/v1/storages/{id}/cache/reconcile": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			node := seedAuditStorageNode(t, rig.st, "rec-node")
			row := seedAuditSharedStorage(t, rig.st, "nfs-rec", proto.StorageNFSCache, node, "")
			return fmt.Sprintf("/api/v1/storages/%d/cache/reconcile", row.ID),
				fmt.Sprintf(`{"mode":"trim","node_uuids":[%q]}`, node.UUID),
				storageObject(row)
		},
	}},
	"DELETE /api/v1/storages/{id}/files": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			row, _, _ := wireAuditStorageFiles(t, rig)
			return fmt.Sprintf("/api/v1/storages/%d/files?path=files/%s.txt", row.ID, auditSentinel), "", storageObject(row)
		},
	}},
	"GET /api/v1/storages/{id}/files/download": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			row, _, _ := wireAuditStorageFiles(t, rig)
			return fmt.Sprintf("/api/v1/storages/%d/files/download?path=files/%s.bin", row.ID, auditSentinel), "", storageObject(row)
		},
	}},
	"POST /api/v1/storages/{id}/files/mkdir": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			row, _, _ := wireAuditStorageFiles(t, rig)
			return fmt.Sprintf("/api/v1/storages/%d/files/mkdir", row.ID),
				fmt.Sprintf(`{"path":"files/%s"}`, auditSentinel), storageObject(row)
		},
	}},
	"POST /api/v1/storages/{id}/files/rename": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			row, _, _ := wireAuditStorageFiles(t, rig)
			return fmt.Sprintf("/api/v1/storages/%d/files/rename", row.ID),
				fmt.Sprintf(`{"from":"files/a-%s","to":"files/b-%s"}`, auditSentinel, auditSentinel), storageObject(row)
		},
	}},
	"PUT /api/v1/storages/{id}/files/upload": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			if _, err := rig.st.EnsureControlPlaneIdentity(); err != nil {
				t.Fatal(err)
			}
			row, _, _ := wireAuditStorageFiles(t, rig)
			return fmt.Sprintf("/api/v1/storages/%d/files/upload?path=files/%s.bin", row.ID, auditSentinel),
				"payload-" + auditSentinel, storageObject(row)
		},
	}},
	"POST /api/v1/storages/{id}/import": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			node := seedAuditStorageNode(t, rig.st, "imp-node")
			row := seedAuditSharedStorage(t, rig.st, "shared-imp", proto.StorageNFS, node, "")
			rig.deps.Online = func(uuid string) bool { return uuid == node.UUID }
			rig.deps.CallNode = func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
				if method == proto.RPCModelInspectDir {
					return inspectionAnswer(t, "/mnt/shared-imp/models/qwen", 2048, recognizedReport), nil
				}
				return nil, fmt.Errorf("unexpected RPC %s", method)
			}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/storages/%d/import", row.ID),
				fmt.Sprintf(`{"items":[{"rel_path":"models/qwen-%s","name":"qwen-imp"}]}`, auditSentinel),
				storageObject(row)
		},
	}},
	"PATCH /api/v1/storages/{id}/node-overrides": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			node := seedAuditStorageNode(t, rig.st, "ovr-node")
			row := seedAuditSharedStorage(t, rig.st, "nfs-ovr", proto.StorageNFSCache, node, "")
			return fmt.Sprintf("/api/v1/storages/%d/node-overrides", row.ID),
				fmt.Sprintf(`{"node_uuids":[%q],"cache_max_bytes":1073741824}`, node.UUID),
				storageObject(row)
		},
	}},
	"POST /api/v1/storages/{id}/remount": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			node := seedAuditStorageNode(t, rig.st, "rmnt-node")
			row := seedAuditSharedStorage(t, rig.st, "nfs-rmnt", proto.StorageNFS, node, "vers=4.1")
			rig.deps.Online = func(uuid string) bool { return uuid == node.UUID }
			rig.deps.NodeCaps = func(string) []string { return []string{proto.CapStorageRemount} }
			rig.deps.CallNode = func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
				if method == proto.RPCStorageRemount {
					return json.Marshal(proto.StorageRemountResult{MountOptions: "rw,vers=4.1"})
				}
				return nil, fmt.Errorf("unexpected RPC %s", method)
			}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/storages/%d/remount", row.ID),
				fmt.Sprintf(`{"node_uuids":[%q]}`, node.UUID), storageObject(row)
		},
	}},
	"POST /api/v1/storages/{id}/scan": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			node := seedAuditStorageNode(t, rig.st, "scan-node")
			row := seedAuditSharedStorage(t, rig.st, "nfs-scan", proto.StorageNFS, node, "")
			rig.deps.Online = func(uuid string) bool { return uuid == node.UUID }
			rig.deps.CallNode = func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
				if method == proto.RPCStorageScan {
					return json.Marshal(proto.StorageScanResult{Complete: true})
				}
				return nil, fmt.Errorf("unexpected RPC %s", method)
			}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/storages/%d/scan", row.ID), `{}`, storageObject(row)
		},
	}},
}

// Storage settings no-op vs multi-setting change, refused remount, all-failed
// import batch, and path/mount-option non-leakage on download/files/storage.
func TestStorageAuditUnchangedRefusalsAndNonLeakage(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	if _, err := st.EnsureControlPlaneIdentity(); err != nil {
		t.Fatal(err)
	}

	// Patch both control_plane_name and reserve_free_bytes -> 2 events in one tx.
	if rec := rig.do(rig.session, http.MethodPatch, "/api/v1/storages/settings", `{"control_plane_name":"site-west","reserve_free_bytes":2048}`); rec.Code != http.StatusOK {
		t.Fatalf("patch both settings = %d %s", rec.Code, rec.Body)
	}
	// Repeat exact same values -> unchanged (0 new events, 0 unreported).
	if rec := rig.do(rig.session, http.MethodPatch, "/api/v1/storages/settings", `{"control_plane_name":"site-west","reserve_free_bytes":2048}`); rec.Code != http.StatusOK {
		t.Fatalf("unchanged settings = %d %s", rec.Code, rec.Body)
	}
	if len(memory.Events()) != 2 || unreported(st) != 0 {
		t.Fatalf("settings events=%d unreported=%d, want 2 and 0", len(memory.Events()), unreported(st))
	}

	// Remount where every requested node is refused (not mounted) -> 1 refused event, 0 unreported.
	node := seedAuditStorageNode(t, st, "rmnt-bad")
	row := seedAuditSharedStorage(t, st, "nfs-edge", proto.StorageNFS, node, "vers=4.1")
	rig.deps.Online = func(uuid string) bool { return uuid == node.UUID }
	rig.deps.NodeCaps = func(string) []string { return nil } // missing CapStorageRemount
	rig.deps.CallNode = func(_ context.Context, _ string, method string, _ any) (json.RawMessage, error) {
		if method == proto.RPCModelInspectDir {
			return nil, messages.NewProductError(ErrorStorageFileNotFound, "not found", nil)
		}
		return json.RawMessage(`{}`), nil
	}
	rig.h = Router(rig.deps)
	if rec := rig.do(rig.session, http.MethodPost, fmt.Sprintf("/api/v1/storages/%d/remount", row.ID), fmt.Sprintf(`{"node_uuids":[%q]}`, node.UUID)); rec.Code != http.StatusOK {
		t.Fatalf("refused remount = %d %s", rec.Code, rec.Body)
	}
	// Import where every item fails inspection -> 1 refused event, 0 unreported.
	if rec := rig.do(rig.session, http.MethodPost, fmt.Sprintf("/api/v1/storages/%d/import", row.ID), `{"items":[{"rel_path":"missing/dir"}]}`); rec.Code != http.StatusOK {
		t.Fatalf("all-failed import = %d %s", rec.Code, rec.Body)
	}

	got := recorded(t, st, memory)
	if len(got) != 4 {
		t.Fatalf("events = %d, want 4: %+v", len(got), got)
	}
	if got[0].ObjectKind != "setting" || got[0].ObjectID != string(store.SettingControlPlane) ||
		got[1].ObjectKind != "setting" || got[1].ObjectID != string(store.SettingStoragePolicy) {
		t.Errorf("settings events = %+v, %+v", got[0], got[1])
	}
	if got[2].Result != auditlog.ResultRefused || got[2].ObjectKind != "storage" || got[2].ObjectID != fmt.Sprint(row.ID) {
		t.Errorf("refused remount event = %+v", got[2])
	}
	if got[3].Result != auditlog.ResultRefused || got[3].ObjectKind != "storage" || got[3].ObjectID != fmt.Sprint(row.ID) {
		t.Errorf("all-failed import event = %+v", got[3])
	}
	if unreported(st) != 0 {
		t.Errorf("unreported = %d, want 0", unreported(st))
	}
}
