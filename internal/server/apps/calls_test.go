package apps

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// offering offers an API and a page; caller calls apps without access to
// models; both is a caller with model access too.
const (
	offering = `name: runs
x-gpuworks:
  schema: 2
  title: {en: Runs, zh: 运行}
  description: {en: Runs, zh: 运行}
services:
  web:
    image: example/runs:1
    x-gpuworks:
      web:
        views:
          - {key: list, path: /list/, label: {en: List, zh: 列表}}
          - {key: board, path: /board/, label: {en: Board, zh: 看板}}
        pages:
          - key: run
            path: /run
            title: {en: Run, zh: 运行}
            params:
              - {name: id, type: string, required: true}
              - {name: tail, type: int, min: 1, default: 100}
      api:
        - {name: runs, path: /api/runs, methods: [GET], title: {en: Runs, zh: 运行}}
`
	caller = `name: caller
x-gpuworks:
  schema: 2
  title: {en: Caller, zh: 调用方}
  description: {en: Calls, zh: 调用}
services:
  web:
    image: example/caller:1
    environment:
      APPS_URL: ${GPUWORKS_APPS_URL:-}
      APPS_TOKEN: ${GPUWORKS_APPS_TOKEN:-}
    x-gpuworks:
      calls: true
`
)

func (r *rig) importCompose(t *testing.T, compose string) {
	t.Helper()
	if _, problems, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: compose, Grants: grantsFor(t, compose, true)}); err != nil || len(problems) > 0 {
		t.Fatalf("import: %v %v", problems, err)
	}
}

func (r *rig) markRunning(t *testing.T, inst dto.AppInstance, generation int64) {
	t.Helper()
	err := r.st.ApplyAppStatuses([]approw.StatusReport{{NodeID: r.a.ID, Status: proto.AppStatus{ID: inst.ID, State: proto.AppRunning, Generation: generation}}})
	if err != nil {
		t.Fatal(err)
	}
}

func newCallsRig(t *testing.T) *rig {
	r := newRig(t)
	r.svc.callTokens = func(id string, generation int64) string { return fmt.Sprintf("tok-%s-%d", id, generation) }
	r.connect(t, r.a, proto.CapApps)
	return r
}

// The catalog lists what an app offers and whether it calls; an instance
// that only calls gets the node-local endpoint, its URL and its token, and
// none of the model gateway's variables.
func TestCallsInTheCatalogAndTheDesiredState(t *testing.T) {
	r := newCallsRig(t)
	r.importCompose(t, offering)
	r.importCompose(t, caller)
	items, err := r.svc.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]dto.AppCatalogEntry{}
	for _, it := range items {
		byName[it.Name] = it
	}
	runs := byName["runs"]
	wantAPIs := []dto.AppAPI{{Name: "runs", Path: "/api/runs", Methods: []string{"GET"}, Title: dto.AppText{EN: "Runs", ZH: "运行"}}}
	if !reflect.DeepEqual(runs.APIs, wantAPIs) || runs.Calls || len(runs.Pages) != 1 || runs.Pages[0].Key != "run" || len(runs.Pages[0].Params) != 2 {
		t.Fatalf("runs = %+v", runs)
	}
	if c := byName["caller"]; !c.Calls || len(c.APIs) != 0 || c.APIs == nil || c.Pages == nil || c.Gateway {
		t.Fatalf("caller = %+v", c)
	}
	raw, _ := json.Marshal(runs.Pages[0])
	if !strings.Contains(string(raw), `"params":[{"name":"id","type":"string","default":null,"required":true`) {
		t.Fatalf("page wire = %s", raw)
	}

	inst := r.create(t, dto.AppInstanceCreateRequest{App: "caller"})
	if inst.GatewayPort == 0 || inst.WebPort != 0 {
		t.Fatalf("caller instance = %+v", inst)
	}
	row, _ := r.st.AppInstanceByID(inst.ID)
	got, err := r.svc.desired(row, "")
	if err != nil {
		t.Fatal(err)
	}
	wantURL := fmt.Sprintf("http://127.0.0.1:%d/apps", inst.GatewayPort)
	if got.spec.GatewayPort != inst.GatewayPort || got.spec.Env["APPS_URL"] != wantURL || got.spec.Env["APPS_TOKEN"] != "tok-"+inst.ID+"-1" ||
		got.spec.Env["OPENAI_API_KEY"] != "" || got.spec.Env["OPENAI_BASE_URL"] != "" {
		t.Fatalf("desired = %+v", got.spec)
	}
	// An instance without an endpoint port (created before its app asked
	// for calls) does not resolve rather than call nowhere.
	row.GatewayPort = 0
	if _, err := r.svc.desired(row, ""); productCode(err) != "APP_SPEC_UNRESOLVED" {
		t.Fatalf("without a port: %v", err)
	}
	// A restart is a new generation, with a new token.
	if err := r.svc.Restart(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	row, _ = r.st.AppInstanceByID(inst.ID)
	if got, _ := r.svc.desired(row, ""); got.spec.Env["APPS_TOKEN"] != "tok-"+inst.ID+"-2" {
		t.Fatalf("after restart: %v", got.spec.Env)
	}
}

func TestCallPartiesAndTheirCache(t *testing.T) {
	r := newCallsRig(t)
	r.importCompose(t, offering)
	r.importCompose(t, caller)
	target := r.create(t, dto.AppInstanceCreateRequest{App: "runs"})
	from := r.create(t, dto.AppInstanceCreateRequest{App: "caller"})
	got, ok := r.svc.CallPartyByName("runs")
	if !ok || got.ID != target.ID || got.App != "runs" || got.Running || got.Calls || len(got.APIs) != 1 || got.NodeUUID != r.a.UUID ||
		got.WebPort != target.WebPort || got.BasePath() != "/" || got.Mode != EntryPort || got.State != approw.StatePending {
		t.Fatalf("by name = %+v %v", got, ok)
	}
	if api, ok := got.API("/api/runs/7"); !ok || api.Name != "runs" {
		t.Fatalf("api = %+v %v", api, ok)
	}
	if _, ok := got.API("/api/runsx"); ok {
		t.Fatal("a sibling path matched")
	}
	r.markRunning(t, target, 1)
	if got, _ := r.svc.CallPartyByName("runs"); !got.Running || got.State != proto.AppRunning {
		t.Fatalf("after running = %+v", got)
	}
	self, ok := r.svc.CallPartyByID(from.ID)
	if !ok || !self.Calls || self.Gateway || self.Name != "caller" || self.Generation != 1 {
		t.Fatalf("by id = %+v %v", self, ok)
	}
	for _, bad := range []string{"", "Runs", "../x"} {
		if _, ok := r.svc.CallPartyByName(bad); ok {
			t.Fatalf("%q resolved", bad)
		}
	}
	if _, ok := r.svc.CallPartyByID("not-an-id"); ok {
		t.Fatal("a malformed ID resolved")
	}
	if _, ok := r.svc.CallPartyByName("nothing"); ok {
		t.Fatal("an unknown name resolved")
	}
	if err := r.svc.Delete(t.Context(), target.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.svc.CallPartyByName("runs"); ok {
		t.Fatal("a deleted instance resolved")
	}
}

func TestDirectoryListsWhatMayBeAddressed(t *testing.T) {
	r := newCallsRig(t)
	r.importCompose(t, offering)
	r.importCompose(t, caller)
	r.installWeb(t)
	r.create(t, dto.AppInstanceCreateRequest{App: "caller"})
	r.create(t, dto.AppInstanceCreateRequest{App: "web"})
	target := r.create(t, dto.AppInstanceCreateRequest{App: "runs", Name: "nightly"})
	entries, err := r.svc.Directory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []dto.AppDirectoryEntry{{
		Name: "nightly", App: "runs", State: approw.StatePending,
		APIs:    []dto.AppDirectoryAPI{{Name: "runs", Path: "/api/runs", Methods: []string{"GET"}, Title: dto.AppText{EN: "Runs", ZH: "运行"}}},
		Pages:   []dto.AppDirectoryPage{{Key: "run", Title: dto.AppText{EN: "Run", ZH: "运行"}, Params: []string{"id", "tail"}, OpenURL: "/apps/open/nightly/run"}},
		OpenURL: "/apps/open/nightly",
	}}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("directory = %+v", entries)
	}
	raw, _ := json.Marshal(entries[0])
	if string(raw) != `{"name":"nightly","app":"runs","state":"pending","running":false,"apis":[{"name":"runs","path":"/api/runs","methods":["GET"],"title":{"en":"Runs","zh":"运行"},"description":{"en":"","zh":""}}],`+
		`"pages":[{"key":"run","title":{"en":"Run","zh":"运行"},"params":["id","tail"],"open_url":"/apps/open/nightly/run"}],"open_url":"/apps/open/nightly"}` {
		t.Fatalf("wire = %s", raw)
	}
	// Built once per change of the apps, served from memory otherwise.
	r.svc.directory.at = time.Now().Add(-time.Hour)
	r.markRunning(t, target, 1)
	entries, _ = r.svc.Directory(t.Context())
	if !entries[0].Running {
		t.Fatalf("after a change = %+v", entries)
	}
	r.svc.directory.entries = nil
	if again, _ := r.svc.Directory(t.Context()); again != nil {
		t.Fatal("an unchanged directory was built again")
	}
}

func TestOpenPage(t *testing.T) {
	r := newCallsRig(t)
	r.importCompose(t, offering)
	r.installWeb(t)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "runs"})
	r.create(t, dto.AppInstanceCreateRequest{App: "web"})

	got, problems, err := r.svc.OpenPage(t.Context(), "runs", "run", map[string]string{"id": "r 1"})
	if err != nil || problems != nil || got.Path != "/run" || got.Query != "id=r+1&tail=100" || got.Page != "run" ||
		got.Instance.ID != inst.ID || got.Title.EN != "Run" {
		t.Fatalf("open = %+v %v %v", got, problems, err)
	}
	// Without a page: the default view, no parameters.
	if got, _, err := r.svc.OpenPage(t.Context(), "runs", "", nil); err != nil || got.Path != "/list/" || got.Query != "" {
		t.Fatalf("default = %+v %v", got, err)
	}
	if got, _, err := r.svc.OpenPage(t.Context(), "web", "", nil); err != nil || got.Path != "/" {
		t.Fatalf("default of an app without views = %+v %v", got, err)
	}
	_, problems, err = r.svc.OpenPage(t.Context(), "runs", "", map[string]string{"x": "1"})
	if productCode(err) != messages.ErrorAppPageParamsInvalid || len(problems) != 1 || problems[0].Code != "APP_PARAM_UNKNOWN" {
		t.Fatalf("default with params: %v %v", problems, err)
	}
	for _, tc := range []struct {
		name, inst, page string
		params           map[string]string
		code             string
		problems         int
	}{
		{"unknown instance", "nothing", "run", nil, messages.ErrorAppInstanceNameUnknown, 0},
		{"malformed name", "No", "run", nil, messages.ErrorAppInstanceNameUnknown, 0},
		{"unknown page", "runs", "other", nil, messages.ErrorAppPageNotFound, 0},
		{"page of an app without pages", "web", "run", nil, messages.ErrorAppPageNotFound, 0},
		{"missing required", "runs", "run", map[string]string{}, messages.ErrorAppPageParamsInvalid, 1},
		{"bad values", "runs", "run", map[string]string{"id": "1", "tail": "0", "x": "y"}, messages.ErrorAppPageParamsInvalid, 2},
	} {
		_, problems, err := r.svc.OpenPage(t.Context(), tc.inst, tc.page, tc.params)
		if productCode(err) != tc.code || len(problems) != tc.problems {
			t.Errorf("%s: %v %v", tc.name, problems, err)
		}
	}
}

// The node-local endpoint carries two permissions that do not imply each
// other: /v1 needs gateway access and the gateway key, /apps is handed to
// the calls handler (which checks the apps token); an instance with calls
// only is refused /v1 even with its own key.
func TestGatewayAndCallsAreIndependent(t *testing.T) {
	g := newGatewayRig(t)
	g.svc.callTokens = func(id string, generation int64) string { return "tok-" + id }
	g.connect(t, g.a, proto.CapApps)
	g.importCompose(t, caller)
	g.installWeb(t)
	callsOnly := g.create(t, dto.AppInstanceCreateRequest{App: "caller", NodeUUID: g.a.UUID})
	modelsOnly := g.create(t, dto.AppInstanceCreateRequest{App: "web", NodeUUID: g.a.UUID})
	keyCalls, _ := g.svc.RevealKey(t.Context(), callsOnly.ID)
	keyModels, _ := g.svc.RevealKey(t.Context(), modelsOnly.ID)

	if status, code := g.request(t, g.a.UUID, callsOnly.ID, keyCalls); status != http.StatusForbidden || code != "FORBIDDEN" {
		t.Fatalf("calls-only instance on /v1: %d %s", status, code)
	}
	if status, code := g.request(t, g.a.UUID, callsOnly.ID, "tok-"+callsOnly.ID); status != http.StatusUnauthorized || code != "UNAUTHORIZED" {
		t.Fatalf("apps token on /v1: %d %s", status, code)
	}
	if status, _ := g.request(t, g.a.UUID, modelsOnly.ID, keyModels); status != http.StatusOK {
		t.Fatalf("gateway instance on /v1: %d", status)
	}

	// Without a calls handler /apps is not served; with one it gets the
	// request and where it came from, whatever the path looks like (the mux
	// would have redirected the dot segment).
	if status := g.raw(t, g.a.UUID, modelsOnly.ID, "/apps/"); status != http.StatusNotFound {
		t.Fatalf("no handler: %d", status)
	}
	var seen []string
	g.gw.SetCalls(func(w http.ResponseWriter, r *http.Request, from CallFrom) {
		seen = append(seen, from.InstanceID+" "+from.NodeUUID+" "+r.URL.EscapedPath())
		w.WriteHeader(http.StatusTeapot)
	})
	for _, path := range []string{"/apps", "/apps/", "/apps/runs/api/../x"} {
		if status := g.raw(t, g.a.UUID, callsOnly.ID, path); status != http.StatusTeapot {
			t.Fatalf("%s: %d", path, status)
		}
	}
	if status := g.raw(t, g.a.UUID, callsOnly.ID, "/appsx"); status != http.StatusNotFound {
		t.Fatalf("/appsx: %d", status)
	}
	want := []string{callsOnly.ID + " " + g.a.UUID + " /apps", callsOnly.ID + " " + g.a.UUID + " /apps/", callsOnly.ID + " " + g.a.UUID + " /apps/runs/api/../x"}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("seen = %v", seen)
	}
}

// raw sends GET path over a gateway stream and returns the status.
func (g *gatewayRig) raw(t *testing.T, nodeUUID, appID, path string) int {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	g.gw.ServeConn(nodeUUID, appID, server)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	go fmt.Fprintf(client, "GET %s HTTP/1.1\r\nHost: gateway\r\nConnection: close\r\n\r\n", path)
	resp, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}
