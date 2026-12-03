package apps

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The ports are listed in the request's order, on the wire and to the
// node. A start of a workspace whose mounted model is no longer readable on
// its node fails with WORKSPACE_MODEL_UNAVAILABLE (not a mount error) and
// asks the node to keep it stopped; a running one is left as it is.
func TestWorkspacePortOrderAndModelMounts(t *testing.T) {
	r, inst, _ := benchRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs, proto.CapAppJobModels, proto.CapAppWorkspaces, proto.CapAppWorkspaceSnapshots)
	m := store.Model{Source: "local", SourceID: "qwen", Revision: "local", Name: "Qwen"}
	if err := r.st.DB().Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	mf := store.ModelFile{ModelID: m.ID, StorageID: r.st.DefaultLocalStorageID(), NodeID: r.a.ID, Path: "/models/qwen", State: proto.MFPresent, Revision: "abc"}
	if err := r.st.DB().Create(&mf).Error; err != nil {
		t.Fatal(err)
	}
	req := wsRequest("lab")
	req.Ports = []dto.AppWorkspacePortRequest{{Name: "zeta", Port: 9000, Protocol: "tcp"}, {Name: "alpha", Port: 8888, Protocol: "http"}, {Name: "ssh", Port: 22, Protocol: "tcp"}}
	req.Mounts = append(req.Mounts, dto.AppWorkspaceMount{Kind: "model", ModelID: m.ID, Target: "/models/qwen"})
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, req, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := func(ports []dto.AppWorkspacePort) []string {
		out := []string{}
		for _, p := range ports {
			out = append(out, p.Name)
		}
		return out
	}
	if got := names(r.workspace(t, ws.ID).Ports); len(got) != 3 || got[0] != "zeta" || got[1] != "alpha" || got[2] != "ssh" {
		t.Fatalf("ports = %v", got)
	}
	body, _ := r.bodyOf(t, ws.ID)
	if len(body.Ports) != 3 || body.Ports[0].Name != "zeta" || len(body.ModelMounts) != 1 || body.ModelMounts[0].HostPath != "/models/qwen" {
		t.Fatalf("body = %+v", body)
	}
	r.reportWS(t, r.a, ws, proto.WorkspaceRunning, body.Generation, body.Binding)
	if _, err := r.svc.StopWorkspace(t.Context(), "", ws.ID); err != nil {
		t.Fatal(err)
	}
	r.reportWS(t, r.a, ws, proto.WorkspaceStopped, body.Generation, body.Binding)

	// The model's files go from the node; a start fails with the model's code.
	if err := r.st.DB().Delete(&mf).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.StartWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceStartRequest{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := r.bodyOf(t, ws.ID); b.Desired != proto.WorkspaceDesiredStopped {
		t.Fatalf("a start without the model's files asks the node to run: %+v", b)
	}
	got := r.workspace(t, ws.ID)
	if got.State != proto.WorkspaceFailed || got.Failure == nil || got.Failure.Code != proto.ErrorWorkspaceModelUnavailable {
		t.Fatalf("start without the model = %+v %+v", got, got.Failure)
	}
}

// A workspace's http port is reached only through an entry port: the path
// entry on the console's origin resolves instances by name and never a
// workspace, whatever the path names (its ID, its name, its instance's
// name with the workspace's).
func TestWorkspaceIsNeverAPathEntry(t *testing.T) {
	r, inst, _ := benchRig(t)
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("lab"), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{ws.ID, ws.Name, inst.Name + "/" + ws.Name, ws.ID + "/web"} {
		if target, ok := r.svc.EntryByName(name); ok && (target.Workspace || strings.HasPrefix(target.ID, "ws-")) {
			t.Fatalf("path entry %q resolves workspace %+v", name, target)
		}
	}
	if target, ok := r.svc.EntryByName(inst.Name); ok && (target.Workspace || strings.HasPrefix(target.ID, "ws-")) {
		t.Fatalf("the instance's path entry resolves a workspace: %+v", target)
	}
}

// The options a create form reads: every connected node with why it cannot
// hold a workspace, whether the instance's data is there, which asked
// models it cannot read and its cards (a held one busy); the models; the
// app's storage mount grants with the storage's name; the bounds.
func TestWorkspaceOptionsDescribeTheForm(t *testing.T) {
	r, inst, storage := benchRig(t)
	m := store.Model{Source: "local", SourceID: "qwen", Revision: "local", Name: "Qwen"}
	if err := r.st.DB().Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	mf := store.ModelFile{ModelID: m.ID, StorageID: r.st.DefaultLocalStorageID(), NodeID: r.a.ID, Path: "/models/qwen", State: proto.MFPresent, Revision: "abc"}
	if err := r.st.DB().Create(&mf).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.SetStorageMountGrants(t.Context(), "workbench", []dto.AppStorageMountGrant{{StorageID: storage, PathPrefix: "datasets", ReadOnly: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("lab", 1), 0); err != nil {
		t.Fatal(err)
	}
	out, err := r.svc.WorkspaceOptions(t.Context(), inst.ID, []uint{m.ID, 9999})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Nodes) != 2 {
		t.Fatalf("nodes = %+v", out.Nodes)
	}
	byName := map[string]dto.AppWorkspaceNodeOption{}
	for _, n := range out.Nodes {
		byName[n.NodeUUID] = n
	}
	a, b := byName[r.a.UUID], byName[r.b.UUID]
	if a.Reason != "" || !a.InstanceData || len(a.GPUs) != 3 || !a.GPUs[0].Idle || a.GPUs[1].Idle || !a.GPUs[2].Idle ||
		len(a.MissingModels) != 1 || a.MissingModels[0] != 9999 {
		t.Fatalf("node a = %+v", a)
	}
	if b.Reason != wsNodeAgent || len(b.GPUs) != 0 || len(b.MissingModels) != 0 {
		t.Fatalf("node b = %+v", b)
	}
	if len(out.Models) != 1 || out.Models[0].ID != m.ID || out.Models[0].SourceID != "qwen" {
		t.Fatalf("models = %+v", out.Models)
	}
	if len(out.StorageMounts) != 1 || out.StorageMounts[0].StorageName != "team" || out.StorageMounts[0].PathPrefix != "datasets" ||
		!out.StorageMounts[0].ReadOnly {
		t.Fatalf("storage mounts = %+v", out.StorageMounts)
	}
	if out.Limits.Workspaces != DefaultWorkspaceLimits.PerInstance || out.Limits.SnapshotMaxBytes != DefaultWorkspaceLimits.SnapshotMaxBytes {
		t.Fatalf("limits = %+v", out.Limits)
	}
	if _, err := r.svc.WorkspaceOptions(t.Context(), "app-000000000000", nil); productCode(err) != messages.ErrorAppInstanceNotFound {
		t.Fatalf("unknown instance: %v", err)
	}
}
