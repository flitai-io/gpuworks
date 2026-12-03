package appplatform

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// fakeWorkspaces records each call as "method scope id" and answers
// what it is told; err fails every call.
type fakeWorkspaces struct {
	mu     sync.Mutex
	calls  []string
	err    error
	user   uint
	origin string
	// actions are the actions every answered workspace lists (none when
	// nil); list is what the list answers.
	actions []string
	list    []dto.AppWorkspace
	// created is the last create request.
	created dto.AppWorkspaceCreateRequest
}

func (f *fakeWorkspaces) record(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
	return f.err
}

func ws(id string) dto.AppWorkspace { return dto.AppWorkspace{ID: id, Actions: []string{}} }

func (f *fakeWorkspaces) ws(id string) dto.AppWorkspace {
	out := ws(id)
	if f.actions != nil {
		out.Actions = append([]string(nil), f.actions...)
	}
	return out
}

func (f *fakeWorkspaces) CreateWorkspace(_ context.Context, inst string, req dto.AppWorkspaceCreateRequest, user uint) (dto.AppWorkspace, error) {
	f.mu.Lock()
	f.user = user
	f.created = req
	f.mu.Unlock()
	return f.ws("ws-000000000001"), f.record("create " + inst + " " + req.Name)
}
func (f *fakeWorkspaces) Workspaces(_ context.Context, inst string) ([]dto.AppWorkspace, error) {
	return f.list, f.record("list " + inst)
}
func (f *fakeWorkspaces) Workspace(_ context.Context, scope, id string) (dto.AppWorkspace, error) {
	return f.ws(id), f.record("get " + scope + " " + id)
}
func (f *fakeWorkspaces) StopWorkspace(_ context.Context, scope, id string) (dto.AppWorkspace, error) {
	return f.ws(id), f.record("stop " + scope + " " + id)
}
func (f *fakeWorkspaces) StartWorkspace(_ context.Context, scope, id string, req dto.AppWorkspaceStartRequest) (dto.AppWorkspace, error) {
	extra := ""
	if req.WithoutGPUs {
		extra = " without"
	}
	return ws(id), f.record("start " + scope + " " + id + extra)
}
func (f *fakeWorkspaces) RestartWorkspace(_ context.Context, scope, id string) (dto.AppWorkspace, error) {
	return ws(id), f.record("restart " + scope + " " + id)
}
func (f *fakeWorkspaces) DeleteWorkspace(_ context.Context, scope, id string) error {
	return f.record("delete " + scope + " " + id)
}
func (f *fakeWorkspaces) PatchWorkspace(_ context.Context, scope, id string, req dto.AppWorkspacePatchRequest) (dto.AppWorkspace, error) {
	return ws(id), f.record("patch " + scope + " " + id)
}
func (f *fakeWorkspaces) RecreateWorkspace(_ context.Context, scope, id string, req dto.AppWorkspaceRecreateRequest) (dto.AppWorkspace, error) {
	return ws(id), f.record("recreate " + scope + " " + id)
}
func (f *fakeWorkspaces) SnapshotWorkspace(_ context.Context, scope, id string, req dto.AppWorkspaceSnapshotRequest) (dto.AppWorkspace, error) {
	return ws(id), f.record("snapshot " + scope + " " + id + " " + req.Name)
}
func (f *fakeWorkspaces) WorkspaceStats(_ context.Context, scope, id string) (dto.AppWorkspaceStats, error) {
	return dto.AppWorkspaceStats{ID: id, GPUs: []dto.AppWorkspaceGPUStat{}}, f.record("stats " + scope + " " + id)
}
func (f *fakeWorkspaces) WorkspaceNode(_ context.Context, scope, id string) (string, error) {
	return nodeUUID, f.record("node " + scope + " " + id)
}
func (f *fakeWorkspaces) WorkspaceOrigin(scope, id string) (string, error) {
	return f.origin, f.record("origin " + scope + " " + id)
}

func (f *fakeWorkspaces) WorkspaceOptions(_ context.Context, inst string, models []uint) (dto.AppWorkspaceOptions, error) {
	ids := []string{}
	for _, m := range models {
		ids = append(ids, strconv.FormatUint(uint64(m), 10))
	}
	return dto.AppWorkspaceOptions{Nodes: []dto.AppWorkspaceNodeOption{}, Models: []dto.AppJobModelRef{},
		StorageMounts: []dto.AppWorkspaceStorageOpt{}}, f.record("options " + inst + " " + strings.Join(ids, ","))
}

type fakeEntry struct{ user uint }

func (f *fakeEntry) PlatformWorkspaceTicket(_ context.Context, inst, id, name, origin string, user uint) (dto.AppWorkspacePortOpen, error) {
	f.user = user
	return dto.AppWorkspacePortOpen{URL: origin + "/?t", EntryPort: 9001}, nil
}
func (f *fakeEntry) ServeWorkspaceTunnel(w http.ResponseWriter, r *http.Request, scope, id, name, who string) error {
	return messages.NewProductError(messages.ErrorWorkspaceNotRunning, "not running", map[string]any{"id": id})
}

func workspaceRig(t *testing.T) (*rig, *fakeWorkspaces, *fakeEntry) {
	t.Helper()
	r := newRig(t)
	f := &fakeWorkspaces{origin: "https://console.example:8800"}
	e := &fakeEntry{}
	r.party.PlatformWorkspaces = true
	r.party.DeclaresPlatform = []string{appspec.PlatformJobs, appspec.PlatformWorkspaces}
	r.parties[instID] = r.party
	identity := appentry.NewIdentityKeys(master)
	r.h = New(Options{Parties: r.parties, Jobs: r.jobs, Models: fakeModels{r.jobs}, Logs: fakeLogs{lines: []string{"a", "b"}}, Keys: NewKeys(master),
		Identity: identity.Secret, Workspaces: f, Entry: e, Log: slog.New(slog.NewTextHandler(r.logs, nil))})
	return r, f, e
}

// Every workspace route reaches the service with the caller's instance as
// its scope, with the status the reference gives it.
func TestWorkspaceRoutesAreScopedToTheCaller(t *testing.T) {
	r, f, _ := workspaceRig(t)
	id := "ws-0123456789ab"
	p := "/platform/v1/workspaces"
	for _, tc := range []struct {
		method, path, body string
		status             int
		call               string
	}{
		{http.MethodPost, p, `{"name":"lab","image":"busybox:1"}`, 201, "create " + instID + " lab"},
		{http.MethodGet, p, "", 200, "list " + instID},
		{http.MethodGet, p + "/options", "", 200, "options " + instID + " "},
		{http.MethodGet, p + "/options?model=12,13&model=12", "", 200, "options " + instID + " 12,13"},
		{http.MethodGet, p + "/" + id, "", 200, "get " + instID + " " + id},
		{http.MethodPatch, p + "/" + id, `{"labels":{"a":"b"}}`, 200, "patch " + instID + " " + id},
		{http.MethodPost, p + "/" + id + "/stop", "", 200, "stop " + instID + " " + id},
		{http.MethodPost, p + "/" + id + "/start", "", 200, "start " + instID + " " + id},
		{http.MethodPost, p + "/" + id + "/start", `{"without_gpus":true}`, 200, "start " + instID + " " + id + " without"},
		{http.MethodPost, p + "/" + id + "/restart", "", 200, "restart " + instID + " " + id},
		{http.MethodPost, p + "/" + id + "/recreate", `{"discard_changes":true}`, 200, "recreate " + instID + " " + id},
		{http.MethodPost, p + "/" + id + "/snapshot", `{"name":"s1"}`, 202, "snapshot " + instID + " " + id + " s1"},
		{http.MethodGet, p + "/" + id + "/stats", "", 200, "stats " + instID + " " + id},
		{http.MethodDelete, p + "/" + id, "", 204, "delete " + instID + " " + id},
	} {
		before := len(f.calls)
		rec := r.do(t, tc.method, tc.path, r.token, tc.body, map[string]string{"Content-Type": "application/json"})
		if rec.Code != tc.status || len(f.calls) != before+1 || f.calls[before] != tc.call {
			t.Fatalf("%s %s: %d %s calls %v", tc.method, tc.path, rec.Code, rec.Body, f.calls[before:])
		}
	}
	if rec := r.do(t, http.MethodGet, p, r.token, "", nil); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("empty list = %s", rec.Body)
	}
	if rec := r.do(t, http.MethodPost, p, r.token, `{"name":"lab","privileged":true}`, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown key (privileged): %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(t, http.MethodGet, p+"/"+id+"/logs?tail=1", r.token, "", nil); rec.Code != 200 || rec.Body.String() != "b\n" {
		t.Fatalf("logs = %d %q", rec.Code, rec.Body)
	}
	if rec := r.do(t, http.MethodGet, p+"/"+id+"/logs?tail=0", r.token, "", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("tail 0: %d", rec.Code)
	}
}

// The platform API offers an app no terminal route, so no answer lists
// the console's terminal action; the other actions pass through in order.
func TestWorkspaceActionsOmitTheConsolesTerminal(t *testing.T) {
	r, f, _ := workspaceRig(t)
	f.actions = []string{"stop", "restart", "delete", "snapshot", "open_port", "terminal"}
	f.list = []dto.AppWorkspace{f.ws("ws-0123456789ab")}
	p := "/platform/v1/workspaces"
	const want = `"actions":["stop","restart","delete","snapshot","open_port"]`
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, p, `{"name":"lab","image":"busybox:1"}`},
		{http.MethodGet, p, ""},
		{http.MethodGet, p + "/ws-0123456789ab", ""},
		{http.MethodPost, p + "/ws-0123456789ab/stop", ""},
	} {
		rec := r.do(t, tc.method, tc.path, r.token, tc.body, map[string]string{"Content-Type": "application/json"})
		if rec.Code >= 300 || !strings.Contains(rec.Body.String(), want) || strings.Contains(rec.Body.String(), `"terminal"`) {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body)
		}
	}
}

// A model in the options query must be a model ID; at most a few are
// checked.
func TestWorkspaceOptionsQuery(t *testing.T) {
	r, f, _ := workspaceRig(t)
	for _, q := range []string{"model=x", "model=0", "model=1,2,3,4,5,6,7,8,9"} {
		if rec := r.do(t, http.MethodGet, "/platform/v1/workspaces/options?"+q, r.token, "", nil); rec.Code != http.StatusBadRequest ||
			code(t, rec) != messages.ErrorFieldInvalid {
			t.Fatalf("%s: %d %s", q, rec.Code, rec.Body)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls = %v", f.calls)
	}
	rec := r.do(t, http.MethodGet, "/platform/v1/workspaces/options", r.token, "", nil)
	if rec.Body.String() != `{"nodes":[],"models":[],"storage_mounts":[],"limits":{"workspaces":0,"cards":0,"snapshot_max_bytes":0}}` {
		t.Fatalf("wire = %s", rec.Body)
	}
}

// Codes reach the app with their statuses; the member is refused to an
// instance that does not declare it, or was not granted it.
func TestWorkspaceCodesAndMemberRefusals(t *testing.T) {
	r, f, _ := workspaceRig(t)
	p := "/platform/v1/workspaces/ws-0123456789ab"
	for want, status := range map[string]int{
		messages.ErrorWorkspaceNotFound:        http.StatusNotFound,
		messages.ErrorWorkspaceCardsBusy:       http.StatusConflict,
		messages.ErrorWorkspaceDiscardRequired: http.StatusBadRequest,
		messages.ErrorWorkspaceMountInvalid:    http.StatusBadRequest,
		messages.ErrorWorkspaceTunnelLimit:     http.StatusTooManyRequests,
	} {
		f.err = messages.NewProductError(want, "refused", nil)
		if rec := r.do(t, http.MethodGet, p, r.token, "", nil); rec.Code != status || code(t, rec) != want {
			t.Fatalf("%s: %d %s", want, rec.Code, rec.Body)
		}
	}
	f.err = nil
	undeclared := r.party
	undeclared.PlatformWorkspaces = false
	undeclared.DeclaresPlatform = []string{appspec.PlatformJobs}
	r.parties[instID] = undeclared
	if rec := r.do(t, http.MethodGet, p, r.token, "", nil); rec.Code != http.StatusForbidden || code(t, rec) != messages.ErrorAppPlatformWorkspacesNotPermitted {
		t.Fatalf("undeclared: %d %s", rec.Code, rec.Body)
	}
	undeclared.DeclaresPlatform = []string{appspec.PlatformJobs, appspec.PlatformWorkspaces}
	r.parties[instID] = undeclared
	if rec := r.do(t, http.MethodGet, p, r.token, "", nil); rec.Code != http.StatusForbidden || code(t, rec) != messages.ErrorAppGrantMissing {
		t.Fatalf("ungranted: %d %s", rec.Code, rec.Body)
	}
	// The jobs member does not open workspaces, nor the other way round.
	if rec := r.do(t, http.MethodGet, "/platform/v1/nodes", r.token, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("jobs still open: %d", rec.Code)
	}
}

// A create request's ssh_user reaches the service as written, and its
// refusal is a 400 with its code and the name.
func TestWorkspaceCreateTakesTheSSHUser(t *testing.T) {
	r, f, _ := workspaceRig(t)
	body := `{"name":"lab","image":"busybox:1.36","ssh_user":"jovyan"}`
	if rec := r.do(t, http.MethodPost, "/platform/v1/workspaces", r.token, body, nil); rec.Code != http.StatusCreated || f.created.SSHUser != "jovyan" {
		t.Fatalf("create: %d %s %+v", rec.Code, rec.Body, f.created)
	}
	f.err = messages.NewProductError(messages.ErrorWorkspaceSSHUserInvalid, "refused", map[string]any{"ssh_user": "-x"})
	rec := r.do(t, http.MethodPost, "/platform/v1/workspaces", r.token, `{"name":"lab","image":"busybox:1.36","ssh_user":"-x"}`, nil)
	if rec.Code != http.StatusBadRequest || code(t, rec) != messages.ErrorWorkspaceSSHUserInvalid || !strings.Contains(rec.Body.String(), `"ssh_user":"-x"`) {
		t.Fatalf("refused: %d %s", rec.Code, rec.Body)
	}
}

// Opening an http port needs the account the app serves (a forwarded
// identity); the URL points at the workspace node's server address; a tcp
// port's refusal before the upgrade is answered in the API's shape.
func TestWorkspacePortOpenNeedsAnAccount(t *testing.T) {
	r, f, e := workspaceRig(t)
	p := "/platform/v1/workspaces/ws-0123456789ab/ports/web/open"
	if rec := r.do(t, http.MethodPost, p, r.token, "", nil); rec.Code != http.StatusBadRequest || code(t, rec) != messages.ErrorAppOnBehalfOfInvalid {
		t.Fatalf("no identity: %d %s", rec.Code, rec.Body)
	}
	identity := appentry.NewIdentityKeys(master)
	value := appentry.SignIdentity(appentry.Identity{UserID: 7, Username: "alice", Role: "admin", Instance: instName,
		IssuedAt: time.Now().Unix(), Expires: time.Now().Add(time.Minute).Unix()}, identity.Secret(instID))
	rec := r.do(t, http.MethodPost, p, r.token, "", map[string]string{appentry.OnBehalfOfHeader: value})
	var out dto.AppWorkspacePortOpen
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.URL != "https://console.example:8800/?t" || e.user != 7 {
		t.Fatalf("open = %d %s user %d", rec.Code, rec.Body, e.user)
	}
	f.origin = ""
	if rec := r.do(t, http.MethodPost, p, r.token, "", map[string]string{appentry.OnBehalfOfHeader: value}); rec.Code != http.StatusConflict {
		t.Fatalf("no recorded server address: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(t, http.MethodGet, "/platform/v1/workspaces/ws-0123456789ab/ports/ssh/tunnel", r.token, "", nil); rec.Code != http.StatusConflict ||
		code(t, rec) != messages.ErrorWorkspaceNotRunning {
		t.Fatalf("tunnel refusal: %d %s", rec.Code, rec.Body)
	}
}
