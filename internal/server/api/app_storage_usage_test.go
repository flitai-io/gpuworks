package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/store"
)

type httpResult struct {
	code int
	body string
}

func result(rec *httptest.ResponseRecorder) httpResult {
	return httpResult{code: rec.Code, body: strings.TrimSpace(rec.Body.String())}
}

// A narrowed storage mount grant on the wire: the grants' answer names the
// workspaces whose mount it no longer allows; a start of one is 409
// WORKSPACE_MOUNT_REVOKED naming the mount and why, and the workspace
// keeps it as its failure. A storage an app uses is not deleted: 409
// STORAGE_IN_USE lists the workspaces and the granted apps beside the
// deployments and instances.
func TestStorageGrantsAndStorageDeletionAgainstAppUse(t *testing.T) {
	r, instID, _ := workspaceRig(t)
	team, err := r.st.CreateStorage(&store.Storage{Name: "team", Type: proto.StorageSharedDir, Enabled: true, AllNodes: true, Path: "/mnt/team"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.ApplyStorageStatus(r.node.ID, proto.StorageStatusReport{Storages: []proto.StorageStatus{
		{ID: team.ID, State: proto.StorageStateReady, Path: team.Path, Writable: true}}}); err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatUint(uint64(team.ID), 10)
	grants := func(mounts string) httpResult {
		return result(r.do(r.session, http.MethodPut, "/api/v1/app-catalog/workbench/grants", `{"grants":["platform.workspaces"],"storage_mounts":`+mounts+`}`))
	}
	if got := grants(`[{"storage_id":` + id + `,"path_prefix":"datasets"}]`); got.code != http.StatusOK || strings.Contains(got.body, "ungranted_workspaces") {
		t.Fatalf("grant: %d %s", got.code, got.body)
	}
	svc := r.deps.Apps.(appsWithEntry).Service
	ws, err := svc.CreateWorkspace(t.Context(), instID, dto.AppWorkspaceCreateRequest{Name: "data", Image: "busybox:1.36",
		Mounts: []dto.AppWorkspaceMount{{Kind: "storage", StorageID: team.ID, SourcePath: "datasets/a", Target: "/datasets"}}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StopWorkspace(t.Context(), "", ws.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: r.node.ID, ID: ws.ID, State: proto.WorkspaceStopped,
		Generation: 1, Binding: 1, Container: true}}); err != nil {
		t.Fatal(err)
	}

	got := grants(`[]`)
	want := `"ungranted_workspaces":[{"id":"` + ws.ID + `","name":"data","instance_id":"` + instID + `","instance_name":"` + ws.InstanceName +
		`","target":"/datasets","reason":"not_granted"}]}`
	if got.code != http.StatusOK || !strings.HasSuffix(got.body, want) {
		t.Fatalf("narrowed grant: %d %s\nwant suffix %s", got.code, got.body, want)
	}

	got = result(r.do(r.session, http.MethodPost, "/api/v1/app-workspaces/"+ws.ID+"/start", `{}`))
	wantStart := `{"code":"WORKSPACE_MOUNT_REVOKED","error":"storage mount /datasets (storage ` + id + `, path \"datasets/a\") is no longer allowed: ` +
		`no storage mount grant of the app covers it any more; recreate the workspace without it, or have an administrator grant it again",` +
		`"params":{"path":"datasets/a","reason":"not_granted","storage_id":` + id + `,"target":"/datasets"}}`
	if got.code != http.StatusConflict || got.body != wantStart {
		t.Fatalf("start: %d\n got %s\nwant %s", got.code, got.body, wantStart)
	}
	got = result(r.do(r.session, http.MethodGet, "/api/v1/app-workspaces/"+ws.ID, ""))
	if !strings.Contains(got.body, `"state":"stopped"`) || !strings.Contains(got.body, `"failure":{"code":"WORKSPACE_MOUNT_REVOKED","params":{},"message":"storage mount /datasets`) {
		t.Fatalf("workspace after a refused start: %s", got.body)
	}

	// The storage cannot go while the workspace mounts it; nor, once the
	// workspace is gone, while an app is granted mounts on it.
	grants(`[{"storage_id":` + id + `,"path_prefix":"datasets"}]`)
	got = result(r.do(r.session, http.MethodDelete, "/api/v1/storages/"+id, ""))
	wantParams := `"params":{"app_instance_count":0,"app_instances":[],"app_storage_grant_count":1,"app_storage_grants":[{"id":"workbench","name":"workbench"}],` +
		`"app_workspace_count":1,"app_workspaces":[{"id":"` + ws.ID + `","name":"data"}],"deployment_count":0,"deployments":[],"instance_count":0,"instances":[]}}`
	if got.code != http.StatusConflict || !strings.HasPrefix(got.body, `{"code":"STORAGE_IN_USE",`) || !strings.HasSuffix(got.body, wantParams) {
		t.Fatalf("delete a used storage: %d\n got %s\nwant suffix %s", got.code, got.body, wantParams)
	}
	if err := svc.DeleteWorkspace(t.Context(), "", ws.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: r.node.ID, ID: ws.ID, Removed: true}}); err != nil {
		t.Fatal(err)
	}
	got = result(r.do(r.session, http.MethodDelete, "/api/v1/storages/"+id, ""))
	var refusal struct {
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	}
	if got.code != http.StatusConflict || json.Unmarshal([]byte(got.body), &refusal) != nil || refusal.Params["app_workspace_count"] != 0.0 ||
		refusal.Params["app_storage_grant_count"] != 1.0 {
		t.Fatalf("delete a storage an app is granted: %d %s", got.code, got.body)
	}
	grants(`[]`)
	if got := result(r.do(r.session, http.MethodDelete, "/api/v1/storages/"+id, "")); got.code != http.StatusNoContent {
		t.Fatalf("delete an unused storage: %d %s", got.code, got.body)
	}
}
