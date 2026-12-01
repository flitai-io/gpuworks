package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// appsOffering offers an API and a page.
const appsOffering = "name: runs\nx-gpuworks:\n  schema: 2\n  title: {en: Runs, zh: 运行}\n  description: {en: R, zh: 运}\n" +
	"services:\n  web:\n    image: example/runs:1\n" +
	"    x-gpuworks:\n" +
	"      web:\n        pages:\n          - {key: run, path: /run, title: {en: Run, zh: 运行}, params: [{name: id, type: int, required: true}]}\n" +
	"      api:\n        - {name: runs, path: /api/runs, methods: [GET, POST], title: {en: Runs, zh: 运行}}\n"

// The forwarded calls and the page opening are for administrators; every
// method an app's API may declare is routed.
func TestAppCallRoutesNeedAnAdministrator(t *testing.T) {
	if !slices.Equal(appCallMethods, appspec.APIMethods) {
		t.Fatalf("routed methods %v, the format's %v", appCallMethods, appspec.APIMethods)
	}
	r := newAppsRig(t)
	for _, route := range [][2]string{
		{http.MethodGet, "/api/v1/apps"},
		{http.MethodGet, "/api/v1/apps/runs/api/runs"},
		{http.MethodPost, "/api/v1/apps/runs/api/runs"},
		{http.MethodDelete, "/api/v1/apps/runs/api/runs"},
		{http.MethodGet, "/api/v1/app-instances/open/runs"},
		{http.MethodGet, "/api/v1/app-instances/open/runs/run"},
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

// An administrator (or a platform token) drives an app's declared API
// through /api/v1/apps: the call reaches the instance with the user's
// identity and without the console's credentials; a read token may only
// read.
func TestAdminCallReachesTheApp(t *testing.T) {
	seen := make(chan *http.Request, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(context.Background())
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"runs":[]}`)
	}))
	t.Cleanup(upstream.Close)
	r := newAppsRigWith(t, nil, dialTunnel{addr: upstream.Listener.Addr().String()})
	inst := r.create(t, appsOffering, false)
	id := inst["id"].(string)

	rec := r.do(r.session, http.MethodGet, "/api/v1/apps/runs/api/runs?x=1", "")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"code":"APP_CALL_NOT_RUNNING"`) {
		t.Fatalf("not running: %d %s", rec.Code, rec.Body)
	}
	if err := r.st.ApplyAppStatuses([]approw.StatusReport{{NodeID: r.node.ID, Status: proto.AppStatus{ID: id, State: proto.AppRunning, Generation: 1}}}); err != nil {
		t.Fatal(err)
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/apps/runs/api/runs?x=1", "")
	if rec.Code != http.StatusOK || rec.Body.String() != `{"runs":[]}` || rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("call: %d %s %v", rec.Code, rec.Body, rec.Header())
	}
	got := <-seen
	if got.URL.Path != "/api/runs" || got.URL.RawQuery != "x=1" || got.Header.Get("Authorization") != "" {
		t.Fatalf("the app saw %s %q auth %q", got.URL.Path, got.URL.RawQuery, got.Header.Get("Authorization"))
	}
	identity, err := appentry.VerifyIdentity(got.Header.Get(appentry.IdentityHeader), appentry.NewIdentityKeys(appsTestMaster).Secret(id), time.Now())
	if err != nil || identity.Username != "admin" || identity.Role != "admin" || identity.Subject != "" || identity.Instance != "runs" {
		t.Fatalf("identity %+v %v", identity, err)
	}

	for _, tc := range []struct {
		method, path string
		status       int
		code         string
	}{
		{http.MethodGet, "/api/v1/apps/nothing/api/runs", 404, "APP_INSTANCE_NAME_UNKNOWN"},
		{http.MethodGet, "/api/v1/apps/runs/admin", 404, "APP_CALL_API_NOT_OFFERED"},
		{http.MethodGet, "/api/v1/apps/runs/api%2Fruns", 400, "APP_CALL_PATH_INVALID"},
		{http.MethodDelete, "/api/v1/apps/runs/api/runs", 405, "APP_CALL_METHOD_NOT_ALLOWED"},
	} {
		if rec := r.do(r.session, tc.method, tc.path, ""); rec.Code != tc.status || !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`) {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body)
		}
	}

	read := r.mint("read")
	if rec := r.do(read, http.MethodGet, "/api/v1/apps/runs/api/runs", ""); rec.Code != http.StatusOK {
		t.Fatalf("read token, GET: %d %s", rec.Code, rec.Body)
	}
	<-seen
	if rec := r.do(read, http.MethodPost, "/api/v1/apps/runs/api/runs", "{}"); rec.Code != http.StatusForbidden {
		t.Fatalf("read token, POST: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.mint("write"), http.MethodPost, "/api/v1/apps/runs/api/runs", "{}"); rec.Code != http.StatusOK {
		t.Fatalf("write token, POST: %d %s", rec.Code, rec.Body)
	}

	rec = r.do(r.session, http.MethodGet, "/api/v1/apps", "")
	var list struct {
		Items []struct {
			Name    string `json:"name"`
			OpenURL string `json:"open_url"`
		} `json:"items"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].OpenURL != "/apps/open/runs" {
		t.Fatalf("directory: %d %s", rec.Code, rec.Body)
	}
}

func TestOpenAppPageWire(t *testing.T) {
	r := newAppsRig(t)
	inst := r.create(t, appsOffering, false)
	rec := r.do(r.session, http.MethodGet, "/api/v1/app-instances/open/runs/run?id=42", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("open: %d %s", rec.Code, rec.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	instance := out["instance"].(map[string]any)
	if out["page"] != "run" || out["path"] != "/run" || out["query"] != "id=42" || instance["id"] != inst["id"] || instance["entry_mode"] != "port" ||
		out["title"].(map[string]any)["zh"] != "运行" || len(out) != 5 {
		t.Fatalf("open = %s", rec.Body)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-instances/open/runs", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"path":"/","query":""`) {
		t.Fatalf("default view: %d %s", rec.Code, rec.Body)
	}
	for _, tc := range []struct {
		path   string
		status int
		code   string
	}{
		{"/api/v1/app-instances/open/nothing/run", 404, "APP_INSTANCE_NAME_UNKNOWN"},
		{"/api/v1/app-instances/open/runs/other", 404, "APP_PAGE_NOT_FOUND"},
		{"/api/v1/app-instances/open/runs/run?id=x", 422, "APP_PAGE_PARAMS_INVALID"},
		{"/api/v1/app-instances/open/runs/run", 422, "APP_PAGE_PARAMS_INVALID"},
	} {
		rec := r.do(r.session, http.MethodGet, tc.path, "")
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`) {
			t.Errorf("%s: %d %s", tc.path, rec.Code, rec.Body)
		}
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/app-instances/open/runs/run?id=x", "")
	if !strings.Contains(rec.Body.String(), `"problems":[{"path":"params.id","line":0,"column":0,"code":"APP_PARAM_VALUE","params":{"param":"id","type":"int","value":"x"}`) {
		t.Fatalf("problems: %s", rec.Body)
	}
}
