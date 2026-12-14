// Package consolemenu drives menu management through the real server: an
// administrator saves a customization over HTTP, every signed-in viewer reads
// the menu their role sees in the console manifest, the customization
// survives a restart, a stale save is refused, and a reset restores the
// default.
package consolemenu

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/testenv"
)

func call(t *testing.T, api *testenv.APIClient, method, path, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, api.BaseURL+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := api.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func login(t *testing.T, env *testenv.Env, username, password string) *testenv.APIClient {
	t.Helper()
	resp, err := http.Post(env.URL()+"/api/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"`+username+`","password":"`+password+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Token string `json:"token"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&body) != nil || body.Token == "" {
		t.Fatalf("login %s: status %d", username, resp.StatusCode)
	}
	return &testenv.APIClient{Client: &http.Client{}, BaseURL: env.URL(), Token: body.Token}
}

func menuOf(t *testing.T, api *testenv.APIClient) dto.ConsoleMenu {
	t.Helper()
	code, body := call(t, api, http.MethodGet, "/api/v1/console/manifest", "")
	if code != http.StatusOK {
		t.Fatalf("manifest = %d %s", code, body)
	}
	var m dto.ConsoleManifest
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	if m.Menu == nil {
		t.Fatalf("no menu in %s", body)
	}
	return *m.Menu
}

func layout(m dto.ConsoleMenu) string {
	var groups []string
	for _, g := range m.Groups {
		var items []string
		for _, it := range g.Items {
			items = append(items, it.ID)
		}
		groups = append(groups, g.ID+":"+strings.Join(items, ","))
	}
	return strings.Join(groups, " ")
}

// defaultLayout is a member's default menu; an administrator's adds the
// apps group. The tenants entry, which only a platform administrator may
// use, shows only while the server offers the tenants page
// (tenants_available), and a server with the default tenant only and no
// tenant capacity does not.
const defaultLayout = "overview:dashboard observability:monitor,scheduling,analytics,task_center compute:providers,nodes,gpus,storage,networks " +
	"models:models,inference_templates,images inference:deployments,batches,playground,evaluations admin:api_keys,logs,settings"

const defaultAdminLayout = "overview:dashboard observability:monitor,scheduling,analytics,task_center compute:providers,nodes,gpus,storage,networks " +
	"models:models,inference_templates,images inference:deployments,batches,playground,evaluations apps:app_center,my_apps admin:api_keys,logs,settings"

func TestMenuManagementThroughTheServer(t *testing.T) {
	env := testenv.New(t)
	admin := env.API(t)
	const viewerPassword = "viewer-test-password-2026"
	if _, _, err := env.Store().CreateExternalUser("viewer", "test_local", "viewer"); err != nil {
		t.Fatal(err)
	}
	if err := env.Store().SetUserPassword("viewer", viewerPassword); err != nil {
		t.Fatal(err)
	}
	viewer := login(t, env, "viewer", viewerPassword)

	if got := layout(menuOf(t, admin)); got != defaultAdminLayout {
		t.Fatalf("default admin menu = %s", got)
	}
	if got := layout(menuOf(t, viewer)); got != defaultLayout {
		t.Fatalf("default user menu = %s", got)
	}
	if code, _ := call(t, viewer, http.MethodGet, "/api/v1/console/menu", ""); code != http.StatusForbidden {
		t.Fatalf("a user read the editable model: %d", code)
	}

	save := `{"revision":0,"landing":"deployments",` +
		`"groups":[{"id":"custom.mine01","custom":true,"position":0,"label":{"en":"Favourites","zh":"常用"}},` +
		`{"id":"overview","position":1,"label":{"en":"","zh":""}},{"id":"observability","position":2,"label":{"en":"","zh":""}},` +
		`{"id":"compute","position":3,"label":{"en":"Hardware","zh":""}},{"id":"models","position":4,"hidden":true,"label":{"en":"","zh":""}},` +
		`{"id":"inference","position":5,"label":{"en":"","zh":""}},{"id":"admin","position":6,"label":{"en":"","zh":""}}],` +
		`"items":[` +
		`{"id":"custom.wiki01","custom":true,"group":"custom.mine01","position":0,"label":{"en":"Wiki","zh":""},"icon":"link","target":{"kind":"external","url":"https://wiki.example.com"}},` +
		`{"id":"deployments","group":"custom.mine01","position":1,"label":{"en":"","zh":""}},` +
		`{"id":"logs","label":{"en":"","zh":""},"roles":["admin"]}]}`
	code, body := call(t, admin, http.MethodPut, "/api/v1/console/menu", save)
	if code != http.StatusOK {
		t.Fatalf("save = %d %s", code, body)
	}
	if code, _ := call(t, viewer, http.MethodPut, "/api/v1/console/menu", save); code != http.StatusForbidden {
		t.Fatalf("a user saved the menu: %d", code)
	}

	check := func(when string) {
		t.Helper()
		a, u := menuOf(t, admin), menuOf(t, viewer)
		wantAdmin := "custom.mine01:custom.wiki01,deployments overview:dashboard observability:monitor,scheduling,analytics,task_center " +
			"compute:providers,nodes,gpus,storage,networks inference:batches,playground,evaluations apps:app_center,my_apps admin:api_keys,logs,settings"
		if got := layout(a); got != wantAdmin {
			t.Fatalf("%s: admin menu = %s", when, got)
		}
		if got := layout(u); got != strings.Replace(wantAdmin, "apps:app_center,my_apps admin:api_keys,logs,settings", "admin:api_keys,settings", 1) {
			t.Fatalf("%s: user menu = %s", when, got)
		}
		if a.Revision != 1 || a.Landing != "/deployments" || a.Groups[3].Label == nil || a.Groups[3].Label.EN != "Hardware" {
			t.Fatalf("%s: admin menu header = %+v %+v", when, a.Revision, a.Groups[3])
		}
		if wiki := a.Groups[0].Items[0]; wiki.Target.Kind != "external" || wiki.Target.URL != "https://wiki.example.com" || wiki.Source != "custom" {
			t.Fatalf("%s: wiki = %+v", when, wiki)
		}
	}
	check("after save")
	env.RestartServer(t)
	admin = env.API(t)
	viewer = login(t, env, "viewer", viewerPassword)
	check("after restart")

	if code, body := call(t, admin, http.MethodPut, "/api/v1/console/menu", save); code != http.StatusConflict || !bytes.Contains(body, []byte("MENU_REVISION_CONFLICT")) {
		t.Fatalf("stale save = %d %s", code, body)
	}
	if code, body := call(t, admin, http.MethodPost, "/api/v1/console/menu/reset", `{"revision":1}`); code != http.StatusOK {
		t.Fatalf("reset = %d %s", code, body)
	}
	if got := layout(menuOf(t, viewer)); got != defaultLayout {
		t.Fatalf("after reset = %s", got)
	}
}
