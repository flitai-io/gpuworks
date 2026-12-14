package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/apprepo"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// appsNodes is the hub as apps see it: one node, connected, running apps.
type appsNodes struct{ uuid string }

func (n appsNodes) Online(uuid string) bool { return uuid == n.uuid }
func (n appsNodes) NodeCaps(uuid string) []string {
	if uuid == n.uuid {
		return []string{proto.CapApps, proto.CapAppJobs, proto.CapAppWorkspaces}
	}
	return nil
}
func (n appsNodes) PushToNode(uuid string, _ proto.StateUpdate) error {
	if uuid != n.uuid {
		return errors.New("node not connected: " + uuid)
	}
	return nil
}
func (appsNodes) AppProgress(string) (float64, bool) { return 0, false }
func (appsNodes) ForgetAppProgress(string)           {}

// appsRig serves the API with the real apps service on its store, an
// online node that runs apps, an administrator's session and a viewer's.
type appsRig struct {
	*tokenRig
	viewer string
	node   *store.Node
	// deps is what the router was built from, for a test that rebuilds it
	// with more (node streams).
	deps Deps
}

func newAppsRig(t *testing.T) *appsRig {
	t.Helper()
	return newAppsRigWith(t, nil, nil)
}

// newAppsRigWith is newAppsRig with an entry port pool and the node's
// loopback reached through tunnel.
func newAppsRigWith(t *testing.T, pool []int, tunnel appentry.Tunneler) *appsRig {
	t.Helper()
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	box, err := auth.NewSecretbox("api-apps-test-master-secret-0123")
	if err != nil {
		t.Fatal(err)
	}
	st.SetSecretbox(box)
	if _, _, _, err := st.EnsureAdmin("admin", "gpuworks-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	admin, _ := st.VerifyUser("admin", "gpuworks-test-password-2026")
	signer, err := auth.NewTokenSigner("apps-api-test-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	session, err := managementSessionTestToken(t, st, signer, auth.Claims{UserID: admin.ID, Username: admin.Username, Role: admin.Role})
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := managementSessionTestToken(t, st, signer, auth.Claims{UserID: admin.ID + 1, Username: "viewer", Role: "viewer"})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("apps-node", store.HashToken("apps-token"), "apps-host")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeState(node.UUID, store.NodeStateOnline); err != nil {
		t.Fatal(err)
	}
	identity, callKeys := appentry.NewIdentityKeys(appsTestMaster), appentry.NewCallKeys(appsTestMaster)
	indexes, err := apprepo.NewCache(t.TempDir(), accelerator.KnownVendors())
	if err != nil {
		t.Fatal(err)
	}
	svc := apps.New(apps.Options{Store: st, Nodes: appsNodes{uuid: node.UUID}, Bus: st.Bus, EntryPorts: pool,
		IdentitySecret: identity.Secret, CallToken: callKeys.Token, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Platform: "v26.12.0", Indexes: indexes, Images: st})
	if tunnel == nil {
		tunnel = unreachableTunnel{}
	}
	entry, err := appentry.New(appentry.Options{Instances: svc, Tunneler: tunnel, Sessions: appsSessions{st: st},
		Ports: pool, Key: []byte(strings.Repeat("k", 32)), Identity: identity, CookieTTL: time.Hour,
		Calls: svc, CallKeys: callKeys, Workspaces: svc})
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{AuthSigner: signer, Store: st, Apps: appsWithEntry{Service: svc, entry: entry}}
	return &appsRig{tokenRig: &tokenRig{t: t, h: Router(deps), st: st, session: session}, viewer: viewer, node: node, deps: deps}
}

const appsTestMaster = "api-apps-entry-master"

// appsWithEntry is apps with the web entry beside them, as the server
// assembles them.
type appsWithEntry struct {
	*apps.Service
	entry *appentry.Service
}

func (x appsWithEntry) Ticket(ctx context.Context, id, origin, session string, userID uint) (dto.AppTicket, error) {
	return x.entry.Ticket(ctx, id, origin, session, userID)
}

func (x appsWithEntry) ServeAppPath(w http.ResponseWriter, r *http.Request, user auth.Claims) {
	x.entry.ServePath(w, r, appentry.User{ID: user.UserID, Username: user.Username, Role: user.Role})
}

func (x appsWithEntry) ServeAppDirectory(w http.ResponseWriter, r *http.Request, user auth.Claims) {
	x.entry.ServeAdminDirectory(w, r, appentry.User{ID: user.UserID, Username: user.Username, Role: user.Role})
}

func (x appsWithEntry) ServeAppCall(w http.ResponseWriter, r *http.Request, user auth.Claims, rest string) {
	x.entry.ServeAdminCall(w, r, appentry.User{ID: user.UserID, Username: user.Username, Role: user.Role}, rest)
}

// appsSessions answers for sessions from the store, as the server does.
type appsSessions struct{ st *store.Store }

func (s appsSessions) SessionUser(hash string) (appentry.User, bool) {
	u, _, err := s.st.ManagementSessionByHash(hash)
	if err != nil {
		return appentry.User{}, false
	}
	return appentry.User{ID: u.ID, Username: u.Username, Role: u.Role}, true
}

// unreachableTunnel is a node whose tunnel never opens.
type unreachableTunnel struct{}

func (unreachableTunnel) OpenTunnel(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("node not connected")
}

const appsWebApp = "name: hello\nx-gpuworks:\n  schema: 2\n  title: {en: Hello, zh: 你好}\n  description: {en: A web app, zh: 网页应用}\n" +
	"services:\n  web:\n    image: example/hello:1\n    x-gpuworks:\n      web: {}\n      gateway: true\n"

// importBody imports compose granting every risky capability it declares,
// console_origin only when consoleOrigin.
func importBody(compose string, consoleOrigin bool) string {
	grants := []string{}
	if spec, problems := appspec.Parse([]byte(compose)); len(problems) == 0 {
		for _, c := range spec.RiskyCapabilities() {
			if c != appspec.CapConsoleOrigin || consoleOrigin {
				grants = append(grants, c)
			}
		}
	}
	raw, _ := json.Marshal(map[string]any{"compose": compose, "grants": grants})
	return string(raw)
}

// Every apps route is for administrators: no session is 401, a viewer's is
// 403, whatever the route.
func TestAppsRoutesNeedAnAdministrator(t *testing.T) {
	r := newAppsRig(t)
	for _, route := range [][2]string{
		{http.MethodGet, "/api/v1/app-catalog"},
		{http.MethodPost, "/api/v1/app-catalog"},
		{http.MethodDelete, "/api/v1/app-catalog/hello"},
		{http.MethodGet, "/api/v1/app-instances"},
		{http.MethodPost, "/api/v1/app-instances"},
		{http.MethodGet, "/api/v1/app-instances/app-0123456789ab"},
		{http.MethodDelete, "/api/v1/app-instances/app-0123456789ab"},
		{http.MethodPost, "/api/v1/app-instances/app-0123456789ab/start"},
		{http.MethodPost, "/api/v1/app-instances/app-0123456789ab/stop"},
		{http.MethodPost, "/api/v1/app-instances/app-0123456789ab/restart"},
		{http.MethodPost, "/api/v1/app-instances/app-0123456789ab/gateway-key/reveal"},
		{http.MethodPost, "/api/v1/app-instances/app-0123456789ab/gateway-key/reset"},
		{http.MethodPost, "/api/v1/app-instances/app-0123456789ab/ticket"},
		{http.MethodGet, "/api/v1/app-instances/app-0123456789ab/logs"},
	} {
		if rec := r.do("", route[0], route[1], ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: %d", route[0], route[1], rec.Code)
		}
		rec := r.do(r.viewer, route[0], route[1], "")
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ErrorAdministratorRequired) {
			t.Errorf("%s %s as a viewer: %d %s", route[0], route[1], rec.Code, rec.Body)
		}
	}
}

// The import and its answer on the wire, literally: a valid file installs
// (201, then 200 when re-imported), one with problems is 422 with each.
func TestImportAppWire(t *testing.T) {
	r := newAppsRig(t)
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(appsWebApp, false))
	if rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	app := got["app"].(map[string]any)
	for key, want := range map[string]any{
		"name": "hello", "source": "imported", "trusted": false, "resident": true, "entry_mode": "port",
		"gateway": true, "sandbox": "", "data": nil, "instances": float64(0), "removable": true,
	} {
		if app[key] != want {
			t.Errorf("app.%s = %#v, want %#v", key, app[key], want)
		}
	}
	if title := app["title"].(map[string]any); title["en"] != "Hello" || title["zh"] != "你好" {
		t.Errorf("title = %v", title)
	}
	for _, key := range []string{"views", "jobs"} {
		if list, ok := app[key].([]any); !ok || len(list) != 0 {
			t.Errorf("%s = %#v, want []", key, app[key])
		}
	}
	if got["created"] != true || got["recreated"] != float64(0) {
		t.Errorf("result = %v", got)
	}
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(appsWebApp, true)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"created":false`) {
		t.Fatalf("re-import: %d %s", rec.Code, rec.Body)
	}

	bad := strings.Replace(appsWebApp, "schema: 2", "schema: 7", 1) + "volumes: {}\n"
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(bad, false))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad file: %d %s", rec.Code, rec.Body)
	}
	var refused struct {
		Code     string         `json:"code"`
		Params   map[string]any `json:"params"`
		Problems []struct {
			Path   string            `json:"path"`
			Line   int               `json:"line"`
			Code   string            `json:"code"`
			Params map[string]string `json:"params"`
		} `json:"problems"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refused); err != nil {
		t.Fatal(err)
	}
	codes := map[string]string{}
	for _, p := range refused.Problems {
		codes[p.Code] = p.Path
		if p.Line == 0 || p.Params == nil {
			t.Errorf("problem without a line or params: %+v", p)
		}
	}
	if refused.Code != "APP_FILE_INVALID" || refused.Params["count"] != float64(len(refused.Problems)) ||
		codes["APP_SCHEMA_UNSUPPORTED"] != "x-gpuworks.schema" || codes["APP_KEY_UNSUPPORTED"] != "volumes" {
		t.Fatalf("refusal = %s", rec.Body)
	}

	// Body validation: a missing file, an undeclared key.
	for _, body := range []string{`{"trusted":true}`, `{"compose":"x","extra":1}`, `not json`} {
		if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", body); rec.Code != http.StatusBadRequest {
			t.Errorf("body %s: %d %s", body, rec.Code, rec.Body)
		}
	}
	// 405 on a method the route does not take.
	if rec := r.do(r.session, http.MethodPut, "/api/v1/app-catalog", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT app-catalog: %d", rec.Code)
	}
	if rec := r.do(r.session, http.MethodPatch, "/api/v1/app-instances/app-0123456789ab", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PATCH app-instance: %d", rec.Code)
	}
}

// An instance from creation to deletion through the routes, with the wire
// shapes and the error statuses.
func TestAppInstanceRoutes(t *testing.T) {
	r := newAppsRig(t)
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(appsWebApp, false)); rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{
		{`{}`, http.StatusBadRequest, "FIELD_INVALID"},
		{`{"app":"nothing"}`, http.StatusNotFound, "APP_NOT_INSTALLED"},
		{`{"app":"hello","name":"Bad Name"}`, http.StatusBadRequest, "APP_INSTANCE_NAME_INVALID"},
		{`{"app":"hello","storage_id":3}`, http.StatusBadRequest, "APP_STORAGE_UNAVAILABLE"},
		{`{"app":"hello","node_uuid":"elsewhere"}`, http.StatusConflict, "APP_NODE_UNSUPPORTED"},
		{`{"app":"hello","image":"x"}`, http.StatusBadRequest, ""},
	} {
		rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances", tc.body)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.code) {
			t.Errorf("create %s: %d %s, want %d %s", tc.body, rec.Code, rec.Body, tc.status, tc.code)
		}
	}
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances", `{"app":"hello"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var inst map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &inst)
	id, _ := inst["id"].(string)
	for key, want := range map[string]any{
		"name": "hello", "app": "hello", "node_uuid": r.node.UUID, "storage_id": float64(0), "storage_name": "",
		"desired": "running", "state": "pending", "code": "", "message": "", "progress": float64(0),
		"generation": float64(1), "entry_mode": "port", "entry_port": float64(0), "entry_path": "",
	} {
		if inst[key] != want {
			t.Errorf("instance.%s = %#v, want %#v", key, inst[key], want)
		}
	}
	if !proto.ValidAppID(id) || inst["web_port"] == float64(0) || inst["gateway_port"] == float64(0) || inst["sandbox"] == nil {
		t.Fatalf("instance = %s", rec.Body)
	}

	rec = r.do(r.session, http.MethodGet, "/api/v1/app-instances", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[{"id":"`+id+`"`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/app-instances/"+id, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"access":{"gateway_url":"http://127.0.0.1:`) || !strings.Contains(rec.Body.String(), `"data_dirs":[]`) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	for _, action := range []string{"stop", "start", "restart", "gateway-key/reset"} {
		if rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances/"+id+"/"+action, ""); rec.Code != http.StatusNoContent {
			t.Fatalf("%s: %d %s", action, rec.Code, rec.Body)
		}
	}
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-instances/"+id+"/gateway-key/reveal", "")
	var key struct {
		Key string `json:"key"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &key) != nil || key.Key == "" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("reveal: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodDelete, "/api/v1/app-catalog/hello", ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "APP_IN_USE") {
		t.Fatalf("delete an app with an instance: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodDelete, "/api/v1/app-instances/"+id, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	for _, route := range [][2]string{
		{http.MethodGet, "/api/v1/app-instances/" + id},
		{http.MethodPost, "/api/v1/app-instances/" + id + "/start"},
		{http.MethodDelete, "/api/v1/app-instances/" + id},
		{http.MethodPost, "/api/v1/app-instances/not-an-id/gateway-key/reveal"},
	} {
		if rec := r.do(r.session, route[0], route[1], ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "APP_INSTANCE_NOT_FOUND") {
			t.Errorf("%s %s: %d %s", route[0], route[1], rec.Code, rec.Body)
		}
	}
	if rec := r.do(r.session, http.MethodDelete, "/api/v1/app-catalog/hello", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete the app: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodDelete, "/api/v1/app-catalog/hello", ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "APP_NOT_INSTALLED") {
		t.Fatalf("delete again: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-catalog", ""); rec.Code != http.StatusOK || rec.Body.String() != `{"items":[],"total":0}`+"\n" {
		t.Fatalf("empty catalog: %d %q", rec.Code, rec.Body)
	}
}

// A server assembled without apps answers APPS_NOT_CONFIGURED.
func TestAppsNotConfigured(t *testing.T) {
	r := newTokenRig(t)
	t.Cleanup(func() { _ = r.st.Close() })
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-catalog", ""); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), ErrorAppsNotConfigured) {
		t.Fatalf("no apps: %d %s", rec.Code, rec.Body)
	}
}
