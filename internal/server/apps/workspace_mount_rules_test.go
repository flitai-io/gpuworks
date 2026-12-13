package apps

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// setStorageGrants replaces workbench's storage mount grants as the grants
// dialog does (its risky grants unchanged) and returns the result.
func (r *rig) setStorageGrants(t *testing.T, grants ...dto.AppStorageMountGrant) dto.AppImportResult {
	t.Helper()
	if grants == nil {
		grants = []dto.AppStorageMountGrant{}
	}
	res, problems, err := r.svc.SetGrants(t.Context(), "workbench", grantsFor(t, fixture(t, "workbench"), false), &grants)
	if err != nil || len(problems) > 0 {
		t.Fatalf("set grants: %v %v", problems, err)
	}
	return res
}

// stoppedWorkspace creates a workspace mounting rel of storage (written
// unless ro), runs it on node a and stops it.
func (r *rig) stoppedWorkspace(t *testing.T, inst dto.AppInstance, name string, storage uint, rel string, ro bool) dto.AppWorkspace {
	t.Helper()
	req := wsRequest(name)
	req.Mounts = append(req.Mounts, dto.AppWorkspaceMount{Kind: "storage", StorageID: storage, SourcePath: rel, Target: "/datasets", ReadOnly: ro})
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, req, 0)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := r.bodyOf(t, ws.ID)
	r.reportWS(t, r.a, ws, proto.WorkspaceRunning, body.Generation, body.Binding)
	if _, err := r.svc.StopWorkspace(t.Context(), "", ws.ID); err != nil {
		t.Fatal(err)
	}
	r.reportWS(t, r.a, ws, proto.WorkspaceStopped, body.Generation, body.Binding)
	return ws
}

// A grant removed or narrowed reaches the workspaces made under it: the
// administrator is told which ones, a start (and a restart, and a
// recreate keeping the mount) is refused with WORKSPACE_MOUNT_REVOKED
// naming the mount and why, the workspace keeps the refusal as its failure
// and stays stopped; given back, the start goes through.
func TestRevokedStorageGrantRefusesTheNextStart(t *testing.T) {
	r, inst, storage := benchRig(t)
	if res := r.setStorageGrants(t, dto.AppStorageMountGrant{StorageID: storage, PathPrefix: "datasets"}); len(res.UngrantedWorkspaces) != 0 {
		t.Fatalf("a grant nothing used names workspaces: %+v", res.UngrantedWorkspaces)
	}
	ws := r.stoppedWorkspace(t, inst, "lab", storage, "datasets/imagenet", false)
	other := r.stoppedWorkspace(t, inst, "reader", storage, "datasets/imagenet", true)

	// Narrowed to read-only: the writing workspace is named, the reading
	// one is not.
	res := r.setStorageGrants(t, dto.AppStorageMountGrant{StorageID: storage, PathPrefix: "datasets", ReadOnly: true})
	if len(res.UngrantedWorkspaces) != 1 || res.UngrantedWorkspaces[0] != (dto.AppUngrantedWorkspace{ID: ws.ID, Name: "lab",
		InstanceID: inst.ID, InstanceName: inst.Name, Target: "/datasets", Reason: mountReadOnly}) {
		t.Fatalf("ungranted = %+v", res.UngrantedWorkspaces)
	}
	_, err := r.svc.StartWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceStartRequest{})
	params := productParams(err)
	if productCode(err) != messages.ErrorWorkspaceMountRevoked || params["target"] != "/datasets" || params["storage_id"] != storage ||
		params["path"] != "datasets/imagenet" || params["reason"] != mountReadOnly {
		t.Fatalf("start under a read-only grant: %v %v", err, params)
	}
	got := r.workspace(t, ws.ID)
	if got.State != proto.WorkspaceStopped || got.Desired != proto.WorkspaceDesiredStopped || got.Failure == nil ||
		got.Failure.Code != messages.ErrorWorkspaceMountRevoked || got.Failure.Message == "" {
		t.Fatalf("refused workspace = %s/%s %+v", got.State, got.Desired, got.Failure)
	}
	if b, _ := r.bodyOf(t, ws.ID); b.Desired != proto.WorkspaceDesiredStopped {
		t.Fatalf("the node is asked to run it: %+v", b)
	}
	if _, err := r.svc.StartWorkspace(t.Context(), "", other.ID, dto.AppWorkspaceStartRequest{}); err != nil {
		t.Fatalf("a read-only mount under a read-only grant: %v", err)
	}
	body, _ := r.bodyOf(t, other.ID)
	r.reportWS(t, r.a, other, proto.WorkspaceRunning, body.Generation, body.Binding)

	// Removed: the reading one is named too, and a recreate that keeps the
	// mount is refused like a start; one without it goes through.
	res = r.setStorageGrants(t)
	if len(res.UngrantedWorkspaces) != 2 || res.UngrantedWorkspaces[0].Reason != mountNotGranted || res.UngrantedWorkspaces[1].Reason != mountNotGranted {
		t.Fatalf("ungranted = %+v", res.UngrantedWorkspaces)
	}
	if _, err := r.svc.RecreateWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceRecreateRequest{DiscardChanges: true}); productCode(err) != messages.ErrorWorkspaceMountRevoked ||
		productParams(err)["reason"] != mountNotGranted {
		t.Fatalf("recreate keeping the mount: %v", err)
	}

	// A running workspace runs on; a restart of it is refused.
	if _, err := r.svc.RestartWorkspace(t.Context(), "", other.ID); productCode(err) != messages.ErrorWorkspaceMountRevoked {
		t.Fatalf("restart: %v", err)
	}
	if got := r.workspace(t, other.ID); got.State != proto.WorkspaceRunning || got.Desired != proto.WorkspaceDesiredRunning {
		t.Fatalf("a refused restart stopped it: %s/%s", got.State, got.Desired)
	}

	// Given back, the start goes through and the failure goes.
	r.setStorageGrants(t, dto.AppStorageMountGrant{StorageID: storage, PathPrefix: "datasets"})
	started, err := r.svc.StartWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceStartRequest{})
	if err != nil || started.Desired != proto.WorkspaceDesiredRunning || started.Failure != nil {
		t.Fatalf("start with the grant back = %+v %v", started, err)
	}

	// Recreated without the storage mount it starts whatever the grants.
	r.setStorageGrants(t)
	if _, err := r.svc.StopWorkspace(t.Context(), "", ws.ID); err != nil {
		t.Fatal(err)
	}
	mounts := []dto.AppWorkspaceMount{{Kind: "data", SourcePath: "home", Target: "/home/jovyan/work"}}
	if _, err := r.svc.RecreateWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceRecreateRequest{DiscardChanges: true, Mounts: mounts}); err != nil {
		t.Fatalf("recreate without the mount: %v", err)
	}
}

// A start the store let through (one that waited for its cards while the
// grants changed) is failed when its body is rendered: the node is asked
// to keep it stopped.
func TestRevokedStorageGrantFailsAPendingStart(t *testing.T) {
	r, inst, storage := benchRig(t)
	r.setStorageGrants(t, dto.AppStorageMountGrant{StorageID: storage, PathPrefix: "datasets"})
	req := wsRequest("lab")
	req.Mounts = append(req.Mounts, dto.AppWorkspaceMount{Kind: "storage", StorageID: storage, SourcePath: "datasets", Target: "/datasets"})
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, req, 0)
	if err != nil {
		t.Fatal(err)
	}
	r.setStorageGrants(t)
	if b, _ := r.bodyOf(t, ws.ID); b.Desired != proto.WorkspaceDesiredStopped {
		t.Fatalf("the node is asked to run it: %+v", b)
	}
	if got := r.workspace(t, ws.ID); got.State != proto.WorkspaceFailed || got.Failure == nil || got.Failure.Code != messages.ErrorWorkspaceMountRevoked {
		t.Fatalf("pending start = %s %+v", got.State, got.Failure)
	}
}

// What the platform keeps on a storage is out of every grant: the empty
// prefix grants the storage less it; a prefix in it is refused at grant
// time (path_reserved, per row); a mount of the root, of the metadata
// directory (another app's data), of a model directory or of a directory
// holding one is refused (WORKSPACE_MOUNT_INVALID, path_reserved) - on a
// shared storage and on a node's local storage alike.
func TestStorageMountsNeverReachReservedPaths(t *testing.T) {
	r, inst, storage := benchRig(t)
	m := store.Model{Source: "huggingface", SourceID: "Qwen/Qwen3", Name: "Qwen3"}
	if err := r.st.DB().Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	local := r.st.DefaultLocalStorageID()
	root, err := r.st.AppStorageRootOn(local, r.a.ID)
	if err != nil || root == "" {
		t.Fatalf("local root = %q %v", root, err)
	}
	for _, mf := range []store.ModelFile{
		{ModelID: m.ID, StorageID: storage, Path: "Qwen/Qwen3", State: proto.MFPresent},
		{ModelID: m.ID, StorageID: local, NodeID: r.a.ID, Path: root + "/huggingface/Qwen_Qwen3-main", State: proto.MFPresent},
	} {
		if err := r.st.DB().Create(&mf).Error; err != nil {
			t.Fatal(err)
		}
	}

	_, err = r.svc.SetStorageMountGrants(t.Context(), "workbench", []dto.AppStorageMountGrant{
		{StorageID: storage, PathPrefix: ".gpuworks/apps"},
		{StorageID: storage, PathPrefix: "Qwen/Qwen3/tokenizer"},
		{StorageID: storage, PathPrefix: "data/.gpuworks-evictions"},
	})
	var refused *storageGrantsInvalid
	if !errors.As(err, &refused) || len(refused.Problems) != 3 {
		t.Fatalf("reserved prefixes: %v", err)
	}
	for i, p := range refused.Problems {
		if p.Params["row"] != i+1 || p.Params["field"] != grantFieldPrefix || p.Params["reason"] != mountReserved || p.Message == "" {
			t.Fatalf("problem %d = %+v", i, p)
		}
	}
	if _, err := r.svc.SetStorageMountGrants(t.Context(), "workbench", []dto.AppStorageMountGrant{{StorageID: storage}, {StorageID: local}, {StorageID: storage, PathPrefix: "Qwen"}}); err != nil {
		t.Fatalf("the empty prefix and a prefix above a model: %v", err)
	}

	for i, tc := range []struct {
		storage uint
		rel     string
	}{
		{storage, ""}, {storage, ".gpuworks/apps/other"}, {storage, "shared/.gpuworks"},
		{storage, "Qwen"}, {storage, "Qwen/Qwen3"}, {storage, "Qwen/Qwen3/tokenizer"},
		{local, ""}, {local, "huggingface"}, {local, "huggingface/Qwen_Qwen3-main"},
	} {
		req := wsRequest("ws-" + string(rune('a'+i)))
		req.Mounts = []dto.AppWorkspaceMount{{Kind: "storage", StorageID: tc.storage, SourcePath: tc.rel, Target: "/x"}}
		if _, err := r.svc.CreateWorkspace(t.Context(), inst.ID, req, 0); productCode(err) != messages.ErrorWorkspaceMountInvalid ||
			productParams(err)["reason"] != mountReserved {
			t.Errorf("mount %d %q: %v", tc.storage, tc.rel, err)
		}
	}
	req := wsRequest("fine")
	req.Mounts = []dto.AppWorkspaceMount{{Kind: "storage", StorageID: storage, SourcePath: "datasets", Target: "/x"},
		{Kind: "storage", StorageID: storage, SourcePath: "Qwen-notes", Target: "/y"}}
	if _, err := r.svc.CreateWorkspace(t.Context(), inst.ID, req, 0); err != nil {
		t.Fatalf("beside the reserved paths: %v", err)
	}
}
