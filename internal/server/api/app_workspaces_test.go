package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The test apps carry the entry's workspace methods as the server's
// adapter does.
func (x appsWithEntry) WorkspacePortTicket(ctx context.Context, id, port, origin, session string, userID uint) (dto.AppWorkspacePortOpen, error) {
	return x.entry.WorkspaceTicket(ctx, id, port, origin, session, userID)
}

func (x appsWithEntry) ServeWorkspaceTunnel(w http.ResponseWriter, r *http.Request, user auth.Claims, id, port string) error {
	return x.entry.ServeWorkspaceTunnel(w, r, "", id, port, "user:"+user.Username)
}

const appsWorkbench = "name: workbench\nx-gpuworks:\n  schema: 2\n  title: {en: Workbench, zh: 工作台}\n  description: {en: W, zh: 工}\n" +
	"services:\n  web:\n    image: example/workbench:1\n    environment:\n      P: ${GPUWORKS_PLATFORM_URL:-}\n" +
	"    x-gpuworks:\n      web: {}\n      platform: [workspaces]\n"

// workspaceRig is the apps rig with the workbench app, an instance and one
// workspace of it on the node.
func workspaceRig(t *testing.T) (*appsRig, string, dto.AppWorkspace) {
	t.Helper()
	r := newAppsRig(t)
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(appsWorkbench, false)); rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances", `{"app":"workbench"}`)
	var inst struct {
		ID string `json:"id"`
	}
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &inst) != nil {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	svc := r.deps.Apps.(appsWithEntry).Service
	ws, err := svc.CreateWorkspace(t.Context(), inst.ID, dto.AppWorkspaceCreateRequest{Name: "lab", Image: "busybox:1.36",
		Ports: []dto.AppWorkspacePortRequest{{Name: "web", Port: 8888, Protocol: "http"}, {Name: "ssh", Port: 22, Protocol: "tcp"}}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r, inst.ID, ws
}

func workspaceRoutes(inst, id string) [][2]string {
	return [][2]string{
		{http.MethodGet, "/api/v1/app-instances/" + inst + "/workspaces"},
		{http.MethodGet, "/api/v1/app-workspaces/" + id},
		{http.MethodPatch, "/api/v1/app-workspaces/" + id},
		{http.MethodDelete, "/api/v1/app-workspaces/" + id},
		{http.MethodPost, "/api/v1/app-workspaces/" + id + "/stop"},
		{http.MethodPost, "/api/v1/app-workspaces/" + id + "/start"},
		{http.MethodPost, "/api/v1/app-workspaces/" + id + "/restart"},
		{http.MethodPost, "/api/v1/app-workspaces/" + id + "/snapshot"},
		{http.MethodGet, "/api/v1/app-workspaces/" + id + "/stats"},
		{http.MethodGet, "/api/v1/app-workspaces/" + id + "/logs"},
		{http.MethodPost, "/api/v1/app-workspaces/" + id + "/ports/web/open"},
		{http.MethodGet, "/api/v1/app-workspaces/" + id + "/terminal"},
		{http.MethodGet, "/api/v1/app-workspaces/" + id + "/tunnel/ssh"},
	}
}

// Every workspace route is for administrators.
func TestAppWorkspaceRoutesNeedAnAdministrator(t *testing.T) {
	r := newAppsRig(t)
	for _, route := range workspaceRoutes("app-0123456789ab", "ws-0123456789ab") {
		if rec := r.do("", route[0], route[1], ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: %d", route[0], route[1], rec.Code)
		}
		if rec := r.do(r.viewer, route[0], route[1], ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ErrorAdministratorRequired) {
			t.Errorf("%s %s as a viewer: %d %s", route[0], route[1], rec.Code, rec.Body)
		}
	}
}

// The routes on a real workspace: list, read, stop, start without cards,
// patch, stats; unknown IDs are 404 WORKSPACE_NOT_FOUND, a wrong method
// 405, an unknown body key 400; deleting the node is refused while it
// holds the workspace.
func TestAppWorkspaceRoutes(t *testing.T) {
	r, inst, ws := workspaceRig(t)
	rec := r.do(r.session, http.MethodGet, "/api/v1/app-instances/"+inst+"/workspaces", "")
	var list dto.List[dto.AppWorkspace]
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].ID != ws.ID {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	for _, key := range []string{`"id":"` + ws.ID + `"`, `"desired":"running"`, `"node":{"uuid":"` + r.node.UUID + `"`, `"connect":{"ssh_command":"ssh -o ProxyCommand=`, `"actions":[`} {
		if !strings.Contains(rec.Body.String(), key) {
			t.Fatalf("list lacks %s: %s", key, rec.Body)
		}
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-workspaces/"+ws.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-workspaces/"+ws.ID+"/stop", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"desired":"stopped"`) {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodPatch, "/api/v1/app-workspaces/"+ws.ID, `{"description":"mine","labels":{"team":"cv"}}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"labels":{"team":"cv"}`) {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodPatch, "/api/v1/app-workspaces/"+ws.ID, `{"image":"x:1"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("an image in a patch: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-workspaces/"+ws.ID+"/stats", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"gpus":[]`) {
		t.Fatalf("stats: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-workspaces/ws-ffffffffffff", ""); rec.Code != http.StatusNotFound ||
		!strings.Contains(rec.Body.String(), `"code":"`+messages.ErrorWorkspaceNotFound+`"`) {
		t.Fatalf("unknown: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodPut, "/api/v1/app-workspaces/"+ws.ID, "{}"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-workspaces/"+ws.ID+"/ports/ssh/open", ""); rec.Code == http.StatusOK {
		t.Fatalf("a tcp port through the entry: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-workspaces/"+ws.ID+"/terminal", ""); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), messages.ErrorWorkspaceNotRunning) {
		t.Fatalf("terminal into a stopped workspace: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-workspaces/"+ws.ID+"/tunnel/ssh", ""); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), messages.ErrorWorkspaceNotRunning) {
		t.Fatalf("tunnel into a stopped workspace: %d %s", rec.Code, rec.Body)
	}
	// A read-only platform token reads the workspace but opens neither its
	// tunnel nor its terminal: both act inside the container.
	read := r.mint("read")
	if rec := r.do(read, http.MethodGet, "/api/v1/app-workspaces/"+ws.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("read token GET: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/tunnel/ssh", "/terminal"} {
		if rec := r.do(read, http.MethodGet, "/api/v1/app-workspaces/"+ws.ID+path, ""); rec.Code != http.StatusForbidden ||
			!strings.Contains(rec.Body.String(), ErrorPlatformTokenReadOnly) {
			t.Fatalf("read token %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := r.do(r.session, http.MethodDelete, "/api/v1/nodes/"+r.node.UUID, ""); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), messages.ErrorNodeHasWorkspaces) {
		t.Fatalf("node delete: %d %s", rec.Code, rec.Body)
	}
	// A forced delete refused for another reason (the app instance on the
	// node) leaves the workspace as it was: its loss is recorded only once
	// the node is gone.
	if rec := r.do(r.session, http.MethodDelete, "/api/v1/nodes/"+r.node.UUID+"?force=true", ""); rec.Code == http.StatusOK {
		t.Fatalf("forced node delete with an app instance: %d %s", rec.Code, rec.Body)
	}
	if got := r.do(r.session, http.MethodGet, "/api/v1/app-workspaces/"+ws.ID, ""); strings.Contains(got.Body.String(), proto.ErrorWorkspaceNodeLost) ||
		!strings.Contains(got.Body.String(), `"uuid":"`+r.node.UUID+`"`) {
		t.Fatalf("after a refused forced node delete: %s", got.Body)
	}
	if rec := r.do(r.session, http.MethodDelete, "/api/v1/app-instances/"+inst, ""); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), messages.ErrorAppInstanceHasWorkspaces) {
		t.Fatalf("instance delete: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodDelete, "/api/v1/app-workspaces/"+ws.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if got := r.do(r.session, http.MethodGet, "/api/v1/app-workspaces/"+ws.ID, ""); !strings.Contains(got.Body.String(), `"desired":"`+proto.WorkspaceDesiredDeleted+`"`) {
		t.Fatalf("after delete: %s", got.Body)
	}
}

// Storage mount grants change with the other permissions, and the catalog
// shows them.
func TestAppGrantsCarryStorageMounts(t *testing.T) {
	r, _, _ := workspaceRig(t)
	rec := r.do(r.session, http.MethodPut, "/api/v1/app-catalog/workbench/grants", `{"grants":["platform.workspaces"],"storage_mounts":[{"storage_id":999,"path_prefix":""}]}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), messages.ErrorAppStorageGrantInvalid) {
		t.Fatalf("an unknown storage: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-catalog", ""); !strings.Contains(rec.Body.String(), `"storage_mounts":[]`) {
		t.Fatalf("catalog: %s", rec.Body)
	}
}

// A refused storage mount grant is 400 APP_STORAGE_GRANT_INVALID naming the
// first field at fault, with every one under "problems": its row
// (1-based), its field (the request's JSON name) and a reason of its own,
// each with an English fallback. Nothing is written.
func TestStorageMountGrantRefusalsOnTheWire(t *testing.T) {
	r, _, _ := workspaceRig(t)
	team, err := r.st.CreateStorage(&store.Storage{Name: "team", Type: proto.StorageSharedDir, Enabled: true, AllNodes: true, Path: "/mnt/team"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatUint(uint64(team.ID), 10)
	// refusal is the whole body of a refusal whose only problem is
	// params/message.
	refusal := func(params, message string) string {
		return `{"code":"APP_STORAGE_GRANT_INVALID","error":"` + message + `","params":` + params +
			`,"problems":[{"code":"APP_STORAGE_GRANT_INVALID","params":` + params + `,"message":"` + message + `"}]}`
	}
	cases := []struct {
		reason, mount, want string
	}{
		{"required", `{"storage_id":0,"path_prefix":""}`,
			refusal(`{"field":"storage_id","reason":"required","row":1}`, "storage mount 1: no storage is chosen")},
		{"unknown_storage", `{"storage_id":999,"path_prefix":""}`,
			refusal(`{"field":"storage_id","reason":"unknown_storage","row":1,"storage_id":999}`, "storage mount 1: storage 999 does not exist")},
		{"path_absolute", `{"storage_id":` + id + `,"path_prefix":"/data"}`,
			refusal(`{"field":"path_prefix","reason":"path_absolute","row":1}`, "storage mount 1: the path prefix must be relative to the storage's root, not start with /")},
		{"path_outside", `{"storage_id":` + id + `,"path_prefix":"data/../../up"}`,
			refusal(`{"field":"path_prefix","reason":"path_outside","row":1}`, "storage mount 1: the path prefix climbs out of the storage (..)")},
		{"path_too_long", `{"storage_id":` + id + `,"path_prefix":"` + strings.Repeat("x", 513) + `"}`,
			refusal(`{"field":"path_prefix","max":512,"reason":"path_too_long","row":1}`, "storage mount 1: the path prefix is longer than 512 bytes")},
		{"path_invalid", `{"storage_id":` + id + `,"path_prefix":"a\u0000b"}`,
			refusal(`{"field":"path_prefix","reason":"path_invalid","row":1}`, "storage mount 1: the path prefix holds a character a path cannot (NUL)")},
		{"path_reserved", `{"storage_id":` + id + `,"path_prefix":".gpuworks/apps/other"}`,
			refusal(`{"field":"path_prefix","reason":"path_reserved","row":1}`, "storage mount 1: the path prefix lies in a path the platform keeps for itself (its .gpuworks directory, a model directory)")},
	}
	for _, c := range cases {
		t.Run(c.reason, func(t *testing.T) {
			rec := r.do(r.session, http.MethodPut, "/api/v1/app-catalog/workbench/grants", `{"grants":["platform.workspaces"],"storage_mounts":[`+c.mount+`]}`)
			if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusBadRequest || got != c.want {
				t.Fatalf("%d\n got %s\nwant %s", rec.Code, got, c.want)
			}
		})
	}

	// Every row is checked: a good row, then two fields of one row at
	// fault, then a row without a storage. The error names the first.
	rec := r.do(r.session, http.MethodPut, "/api/v1/app-catalog/workbench/grants", `{"grants":["platform.workspaces"],"storage_mounts":[`+
		`{"storage_id":`+id+`,"path_prefix":"datasets"},{"storage_id":999,"path_prefix":"/x"},{"storage_id":0,"path_prefix":"ok"}]}`)
	var body struct {
		Code     string `json:"code"`
		Params   map[string]any
		Problems []struct {
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		} `json:"problems"`
	}
	if rec.Code != http.StatusBadRequest || json.Unmarshal(rec.Body.Bytes(), &body) != nil || len(body.Problems) != 3 {
		t.Fatalf("several rows: %d %s", rec.Code, rec.Body)
	}
	for i, want := range [][3]any{{2.0, "storage_id", "unknown_storage"}, {2.0, "path_prefix", "path_absolute"}, {3.0, "storage_id", "required"}} {
		p := body.Problems[i].Params
		if body.Problems[i].Code != messages.ErrorAppStorageGrantInvalid || p["row"] != want[0] || p["field"] != want[1] || p["reason"] != want[2] {
			t.Fatalf("problem %d = %v, want %v", i, p, want)
		}
	}
	if body.Params["row"] != 2.0 || body.Params["reason"] != "unknown_storage" {
		t.Fatalf("the error names %v, want the first problem", body.Params)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-catalog", ""); !strings.Contains(rec.Body.String(), `"storage_mounts":[]`) {
		t.Fatalf("a refusal wrote grants: %s", rec.Body)
	}
}
