package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/consolemenu"
	"gpuworks.ai/gpuworks/internal/server/menu"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// consoleMenuFixturePath is the default menu, as the manifest sends it, that
// the console's own tests render. One copy on disk lets a console test fail
// when the server's menu changes shape.
const consoleMenuFixturePath = "../../../ui/tests/fixtures/consoleMenuDefault.json"

// consoleMenuFixtureEnv regenerates the fixture instead of comparing.
const consoleMenuFixtureEnv = "GPUWORKS_UPDATE_CONSOLE_MENU_FIXTURE"

type menuRig struct {
	t           *testing.T
	st          *store.Store
	h           http.Handler
	admin, user string
	// other is an administrator of another tenant (tenant 2).
	other string
}

func newMenuRig(t *testing.T) *menuRig {
	t.Helper()
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, admin := roleTestToken(t, st, "admin")
	_, user := roleTestToken(t, st, "user")
	if err := st.DB().Create(&store.Tenant{ID: 2, Slug: "second", Name: "Second"}).Error; err != nil {
		t.Fatal(err)
	}
	u := store.User{TenantID: 2, Username: "chief", Role: "admin"}
	if err := st.DB().Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	_, session, err := st.CreateManagementSession(&u, time.Hour, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	other, err := signer.Sign(auth.Claims{UserID: u.ID, Username: u.Username, Role: u.Role, SessionID: session.TokenHash, TenantID: 2})
	if err != nil {
		t.Fatal(err)
	}
	return &menuRig{t: t, st: st, h: Router(Deps{Store: st, AuthSigner: signer, Menus: consolemenu.New(st)}), admin: admin, user: user, other: other}
}

func (m *menuRig) do(token, method, path, body string) (int, string) {
	m.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	m.h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func (m *menuRig) manifestMenu(token string) dto.ConsoleMenu {
	m.t.Helper()
	code, body := m.do(token, http.MethodGet, "/api/v1/console/manifest", "")
	if code != http.StatusOK {
		m.t.Fatalf("manifest = %d %s", code, body)
	}
	var out dto.ConsoleManifest
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		m.t.Fatal(err)
	}
	if out.Menu == nil {
		m.t.Fatalf("no menu in %s", body)
	}
	return *out.Menu
}

func menuIDs(m dto.ConsoleMenu) []string {
	var out []string
	for _, g := range m.Groups {
		var items []string
		for _, it := range g.Items {
			items = append(items, it.ID)
		}
		out = append(out, g.ID+":"+strings.Join(items, ","))
	}
	return out
}

// consoleMenuViewersFixturePath holds the default menu of the other viewers
// the console's tests render: a member of the default tenant and an
// administrator of another tenant, as the manifest sends them.
const consoleMenuViewersFixturePath = "../../../ui/tests/fixtures/consoleMenuViewers.json"

// checkConsoleFixture compares got, indented, with the fixture at path, or
// writes it there under consoleMenuFixtureEnv.
func checkConsoleFixture(t *testing.T, path string, got []byte) {
	t.Helper()
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, got, "", "  "); err != nil {
		t.Fatal(err)
	}
	pretty.WriteByte('\n')
	if os.Getenv(consoleMenuFixtureEnv) != "" {
		if err := os.WriteFile(path, pretty.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pretty.Bytes(), want) {
		t.Fatalf("the menu differs from %s; rerun with %s=1 if intended:\n%s", path, consoleMenuFixtureEnv, pretty.String())
	}
}

// manifestMenuWire is the manifest's menu, byte for byte as the server
// writes it (the last member of the manifest).
func (m *menuRig) manifestMenuWire(token string) []byte {
	m.t.Helper()
	code, body := m.do(token, http.MethodGet, "/api/v1/console/manifest", "")
	if code != http.StatusOK {
		m.t.Fatalf("manifest = %d %s", code, body)
	}
	at := strings.Index(body, `,"menu":`)
	if at < 0 || !strings.HasSuffix(body, "}") {
		m.t.Fatalf("no menu in %s", body)
	}
	return []byte(body[at+len(`,"menu":`) : len(body)-1])
}

// The default menu on the wire, byte for byte, is the console's fixture:
// the administrator's in consoleMenuDefault.json, a member's and another
// tenant's administrator's in consoleMenuViewers.json.
func TestDefaultConsoleMenuIsTheConsoleFixture(t *testing.T) {
	rig := newMenuRig(t)
	checkConsoleFixture(t, consoleMenuFixturePath, rig.manifestMenuWire(rig.admin))
	viewers := `{"member":` + string(rig.manifestMenuWire(rig.user)) + `,"other_tenant_admin":` + string(rig.manifestMenuWire(rig.other)) + `}`
	checkConsoleFixture(t, consoleMenuViewersFixturePath, []byte(viewers))
}

// The menu holds only the pages the viewer may use, by the actions the
// manifest lists: a member of the default tenant everything but the
// tenants page (tenants.manage is a platform administrator's), an
// administrator of another tenant the pages the tenant action allowlist
// lets them read, and the start page is the first of them, not a refused
// dashboard. Extension entries reach only the default tenant.
func TestConsoleMenuFollowsTheViewersActions(t *testing.T) {
	rig := newMenuRig(t)
	admin := rig.manifestMenu(rig.admin)
	if got := strings.Join(menuIDs(admin), " "); !strings.HasSuffix(got, "admin:api_keys,logs,settings,tenants") || admin.Landing != "/dashboard" {
		t.Fatalf("admin menu = %s landing %s", got, admin.Landing)
	}
	member := rig.manifestMenu(rig.user)
	// A member has neither the tenants entry nor the apps group (apps.read
	// and tenants.manage are a platform administrator's).
	if got := strings.Join(menuIDs(member), " "); got != strings.Replace(strings.Replace(strings.Join(menuIDs(admin), " "), ",tenants", "", 1), " apps:app_center,my_apps", "", 1) || member.Landing != "/dashboard" {
		t.Fatalf("member menu = %s landing %s", got, member.Landing)
	}
	other := rig.manifestMenu(rig.other)
	if got := strings.Join(menuIDs(other), " "); got != "models:models,inference_templates,images inference:deployments,batches,evaluations admin:api_keys" || other.Landing != "/models" {
		t.Fatalf("other tenant's administrator menu = %s landing %s", got, other.Landing)
	}
	// An administrator's chosen start page holds for whoever may use it;
	// a viewer who may not falls back to the first page they may use.
	save := `{"revision":0,"landing":"nodes","groups":[],"items":[]}`
	if code, body := rig.do(rig.admin, http.MethodPut, "/api/v1/console/menu", save); code != http.StatusOK {
		t.Fatalf("save = %d %s", code, body)
	}
	if got := rig.manifestMenu(rig.user).Landing; got != "/nodes" {
		t.Fatalf("member landing = %s", got)
	}
	if got := rig.manifestMenu(rig.other).Landing; got != "/models" {
		t.Fatalf("other tenant's administrator landing = %s", got)
	}
	// Another tenant's administrator manages no settings, menu management
	// included.
	if code, body := rig.do(rig.other, http.MethodGet, "/api/v1/console/menu", ""); code != http.StatusForbidden || !strings.Contains(body, ErrorActionNotAllowed) {
		t.Fatalf("other tenant's administrator editor = %d %s", code, body)
	}
}

// Who may do what: anyone signed in reads their menu in the manifest; only an
// administrator reads the editable model, previews, saves or resets it.
func TestConsoleMenuRoutesAuthorization(t *testing.T) {
	rig := newMenuRig(t)
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/console/menu", ""},
		{http.MethodPut, "/api/v1/console/menu", `{"revision":0,"landing":"","groups":[],"items":[]}`},
		{http.MethodPost, "/api/v1/console/menu/preview", `{"revision":0,"landing":"","groups":[],"items":[]}`},
		{http.MethodPost, "/api/v1/console/menu/reset", `{"revision":0}`},
	}
	for _, rt := range routes {
		if code, _ := rig.do("", rt.method, rt.path, rt.body); code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s %s = %d", rt.method, rt.path, code)
		}
		if code, body := rig.do(rig.user, rt.method, rt.path, rt.body); code != http.StatusForbidden || !strings.Contains(body, ErrorAdministratorRequired) {
			t.Fatalf("user %s %s = %d %s", rt.method, rt.path, code, body)
		}
	}
	if rev, _ := rig.st.MenuRevision(); rev != 0 {
		t.Fatalf("refused writes moved the revision to %d", rev)
	}
	for _, method := range []string{http.MethodDelete, http.MethodPatch} {
		if code, _ := rig.do(rig.admin, method, "/api/v1/console/menu", ""); code != http.StatusMethodNotAllowed {
			t.Fatalf("%s = %d", method, code)
		}
	}
}

// The editable model on the wire: exact keys for one built-in item, a
// customized one and a custom one, and the defaults and limits beside them.
func TestConsoleMenuEditorWire(t *testing.T) {
	rig := newMenuRig(t)
	save := `{"revision":0,"landing":"custom.wiki01",` +
		`"groups":[{"id":"custom.mine01","custom":true,"position":0,"label":{"en":"Mine","zh":"我的"}},` +
		`{"id":"overview","position":1,"label":{"en":"","zh":""}},{"id":"observability","position":2,"label":{"en":"","zh":""}},` +
		`{"id":"compute","position":3,"label":{"en":"","zh":""}},{"id":"models","position":4,"hidden":true,"label":{"en":"","zh":""}},` +
		`{"id":"inference","position":5,"label":{"en":"","zh":""}},{"id":"admin","position":6,"label":{"en":"Admin","zh":""}}],` +
		`"items":[{"id":"custom.wiki01","custom":true,"group":"custom.mine01","position":0,"label":{"en":"Wiki","zh":"知识库"},"icon":"link","target":{"kind":"internal","path":"/settings#menu"}},` +
		`{"id":"logs","label":{"en":"  Log search ","zh":""},"roles":["admin"]},` +
		`{"id":"nodes","group":"compute","label":{"en":"","zh":""}}]}`
	code, body := rig.do(rig.admin, http.MethodPut, "/api/v1/console/menu", save)
	if code != http.StatusOK {
		t.Fatalf("save = %d %s", code, body)
	}
	var ed dto.MenuEditor
	if err := json.Unmarshal([]byte(body), &ed); err != nil {
		t.Fatal(err)
	}
	if ed.Revision != 1 || ed.UpdatedBy != "admin" || ed.UpdatedAt == nil || ed.Landing != "custom.wiki01" || ed.DefaultLanding != "dashboard" {
		t.Fatalf("header = %+v", ed)
	}
	if strings.Join(ed.Roles, ",") != "admin,user" || len(ed.Icons) == 0 || ed.Limits != (dto.MenuEditorLimits{Label: 64, URL: 2048, CustomGroups: 32, CustomItems: 128}) {
		t.Fatalf("dictionaries = %v %v %+v", ed.Roles, ed.Icons, ed.Limits)
	}
	if len(ed.Groups) != 8 || ed.Groups[0].ID != "custom.mine01" || ed.Groups[4].ID != "models" || !ed.Groups[4].Hidden {
		t.Fatalf("groups = %+v", ed.Groups)
	}
	wire := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	if got := wire(ed.Groups[0]); got != `{"id":"custom.mine01","source":"custom","label":{"en":"Mine","zh":"我的"},"hidden":false,"items":[`+
		`{"id":"custom.wiki01","source":"custom","label":{"en":"Wiki","zh":"知识库"},"icon":"link","target":{"kind":"internal","path":"/settings#menu"},"hidden":false,"roles":["admin","user"],"roles_set":false,"allowed_roles":["admin","user"]}]}` {
		t.Fatalf("custom group wire = %s", got)
	}
	admin := ed.Groups[7]
	if got := wire(admin.Items[1]); got != `{"id":"logs","source":"builtin","label_key":"navigation.logs","label":{"en":"Log search","zh":""},"icon":"logs","target":{"kind":"internal","path":"/logs"},"hidden":false,"roles":["admin"],"roles_set":true,"allowed_roles":["admin","user"],"default_group":"admin"}` {
		t.Fatalf("customized item wire = %s", got)
	}
	if got := wire(admin.Items[2]); got != `{"id":"settings","source":"builtin","label_key":"navigation.settings","label":{"en":"","zh":""},"icon":"settings","target":{"kind":"internal","path":"/settings"},"hidden":false,"roles":["admin","user"],"roles_set":false,"allowed_roles":["admin","user"],"default_group":"admin","required":true}` {
		t.Fatalf("settings wire = %s", got)
	}
	if len(ed.Defaults) != 7 || wire(ed.Defaults[2]) != `{"id":"compute","items":["providers","nodes","gpus","storage","networks"]}` {
		t.Fatalf("defaults = %s", wire(ed.Defaults))
	}
	// The no-op entry for nodes (its own group, nothing changed) was not stored.
	o, _ := rig.st.MenuOverrides()
	for _, it := range o.Items {
		if it.ID == "nodes" {
			t.Fatalf("a no-op override was stored: %+v", it)
		}
	}
	// Round trip of the save body through its DTO.
	var req dto.MenuSave
	if err := json.Unmarshal([]byte(save), &req); err != nil {
		t.Fatal(err)
	}
	if req.Items[1].Roles == nil || len(*req.Items[1].Roles) != 1 || req.Items[2].Roles != nil || req.Items[0].Target == nil {
		t.Fatalf("decoded save = %+v", req.Items)
	}

	// What each role now sees in the manifest.
	admins := rig.manifestMenu(rig.admin)
	if admins.Revision != 1 || admins.Landing != "/settings#menu" || admins.Groups[0].ID != "custom.mine01" {
		t.Fatalf("admin menu = %+v", admins)
	}
	if got := strings.Join(menuIDs(admins), " "); strings.Contains(got, "models:") || !strings.Contains(got, "admin:api_keys,logs,settings") {
		t.Fatalf("admin menu = %s", got)
	}
	if got := wire(admins.Groups[0]); got != `{"id":"custom.mine01","label":{"en":"Mine","zh":"我的"},"items":[{"id":"custom.wiki01","source":"custom","label":{"en":"Wiki","zh":"知识库"},"icon":"link","target":{"kind":"internal","path":"/settings#menu"}}]}` {
		t.Fatalf("effective custom group wire = %s", got)
	}
	if got := strings.Join(menuIDs(rig.manifestMenu(rig.user)), " "); !strings.Contains(got, "admin:api_keys,settings") || strings.Contains(got, "logs") {
		t.Fatalf("user menu = %s", got)
	}
}

// Refusals carry their code and the field at fault; a stale revision is a 409
// with the current revision; nothing refused is stored.
func TestConsoleMenuSaveRefusals(t *testing.T) {
	rig := newMenuRig(t)
	cases := []struct {
		name, body, code, field string
		status                  int
	}{
		{"javascript url", `{"revision":0,"items":[{"id":"custom.bad001","custom":true,"group":"admin","label":{"en":"x","zh":""},"icon":"link","target":{"kind":"external","url":"javascript:alert(1)"}}]}`,
			messages.ErrorMenuTargetURLInvalid, "target.url", http.StatusBadRequest},
		{"unknown page", `{"revision":0,"items":[{"id":"custom.bad001","custom":true,"group":"admin","label":{"en":"x","zh":""},"icon":"link","target":{"kind":"internal","path":"/nope"}}]}`,
			messages.ErrorMenuTargetPathUnknown, "target.path", http.StatusBadRequest},
		{"hide settings", `{"revision":0,"items":[{"id":"settings","hidden":true,"label":{"en":"","zh":""}}]}`,
			messages.ErrorMenuSettingsRequired, "", http.StatusBadRequest},
		{"widen", `{"revision":0,"items":[{"id":"nodes","roles":["admin","root"],"label":{"en":"","zh":""}}]}`,
			messages.ErrorMenuRoleNotAllowed, "roles", http.StatusBadRequest},
		{"unknown entry", `{"revision":0,"items":[{"id":"ext:gone:x","label":{"en":"","zh":""}}]}`,
			messages.ErrorMenuEntryUnknown, "", http.StatusBadRequest},
		{"unknown field", `{"revision":0,"items":[],"colour":"red"}`, "", "", http.StatusBadRequest},
		{"not json", `{`, "", "", http.StatusBadRequest},
	}
	for _, tc := range cases {
		for _, path := range []string{"/api/v1/console/menu", "/api/v1/console/menu/preview"} {
			method := http.MethodPut
			if strings.HasSuffix(path, "preview") {
				method = http.MethodPost
			}
			code, body := rig.do(rig.admin, method, path, tc.body)
			if code != tc.status {
				t.Fatalf("%s %s = %d %s", tc.name, path, code, body)
			}
			if tc.code == "" {
				continue
			}
			var e struct {
				Code   string         `json:"code"`
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal([]byte(body), &e); err != nil || e.Code != tc.code {
				t.Fatalf("%s %s = %s", tc.name, path, body)
			}
			if tc.field != "" && e.Params["field"] != tc.field {
				t.Fatalf("%s field = %v", tc.name, e.Params["field"])
			}
		}
	}
	if rev, _ := rig.st.MenuRevision(); rev != 0 {
		t.Fatalf("a refused save moved the revision to %d", rev)
	}

	// Two administrators from revision 0: the first wins, the second gets 409.
	first := `{"revision":0,"items":[{"id":"gpus","hidden":true,"label":{"en":"","zh":""}}]}`
	if code, body := rig.do(rig.admin, http.MethodPut, "/api/v1/console/menu", first); code != http.StatusOK {
		t.Fatalf("first save = %d %s", code, body)
	}
	second := `{"revision":0,"items":[{"id":"nodes","hidden":true,"label":{"en":"","zh":""}}]}`
	code, body := rig.do(rig.admin, http.MethodPut, "/api/v1/console/menu", second)
	if code != http.StatusConflict || !strings.Contains(body, `"code":"MENU_REVISION_CONFLICT"`) || !strings.Contains(body, `"revision":1`) {
		t.Fatalf("stale save = %d %s", code, body)
	}
	if code, body := rig.do(rig.admin, http.MethodPost, "/api/v1/console/menu/reset", `{"revision":0}`); code != http.StatusConflict {
		t.Fatalf("stale reset = %d %s", code, body)
	}
	o, _ := rig.st.MenuOverrides()
	if o.Revision != 1 || len(o.Items) != 1 || o.Items[0].ID != "gpus" {
		t.Fatalf("after the refused save = %+v", o)
	}

	// Reset returns the menu to the default.
	code, body = rig.do(rig.admin, http.MethodPost, "/api/v1/console/menu/reset", `{"revision":1}`)
	if code != http.StatusOK || !strings.Contains(body, `"revision":2`) {
		t.Fatalf("reset = %d %s", code, body)
	}
	if got := strings.Join(menuIDs(rig.manifestMenu(rig.user)), " "); !strings.Contains(got, "compute:providers,nodes,gpus,storage,networks") {
		t.Fatalf("after reset = %s", got)
	}
}

// A preview resolves each role's menu from the proposal and stores nothing.
func TestConsoleMenuPreview(t *testing.T) {
	rig := newMenuRig(t)
	code, body := rig.do(rig.admin, http.MethodPost, "/api/v1/console/menu/preview",
		`{"revision":0,"landing":"","groups":[],"items":[{"id":"logs","roles":["admin"],"label":{"en":"","zh":""}},{"id":"dashboard","hidden":true,"label":{"en":"","zh":""}}]}`)
	if code != http.StatusOK {
		t.Fatalf("preview = %d %s", code, body)
	}
	var p dto.MenuPreview
	if err := json.Unmarshal([]byte(body), &p); err != nil || len(p.Roles) != 2 || p.Roles[0].Role != "admin" || p.Roles[1].Role != "user" {
		t.Fatalf("preview = %s", body)
	}
	if got := strings.Join(menuIDs(p.Roles[1].Menu), " "); strings.Contains(got, "logs") || strings.Contains(got, "overview") || p.Roles[1].Menu.Landing != "/monitor" {
		t.Fatalf("user preview = %s landing %s", got, p.Roles[1].Menu.Landing)
	}
	if got := strings.Join(menuIDs(p.Roles[0].Menu), " "); !strings.Contains(got, "logs") {
		t.Fatalf("admin preview = %s", got)
	}
	if rev, _ := rig.st.MenuRevision(); rev != 0 {
		t.Fatal("a preview stored something")
	}
}

// The tenants entry follows the manifest's tenants_available: with another
// tenant the administrator is offered the page and the menu holds it; on a
// server with the default tenant only, where no extension sets a tenant
// capacity (so none can be created), neither the flag nor the entry is
// sent, though the administrator may take tenants.manage.
func TestConsoleMenuOffersTenantsOnlyWithTheManifest(t *testing.T) {
	rig := newMenuRig(t)
	if code, body := rig.do(rig.admin, http.MethodGet, "/api/v1/console/manifest", ""); code != http.StatusOK || !strings.Contains(body, `"tenants_available":true`) || !strings.Contains(body, `"id":"tenants"`) {
		t.Fatalf("with another tenant: %d %s", code, body)
	}

	st, err := store.Open("file:"+t.Name()+"-single?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, admin := roleTestToken(t, st, "admin")
	h := Router(Deps{Store: st, AuthSigner: signer, Menus: consolemenu.New(st)})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/console/manifest", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, `"tenants_available"`) || !strings.Contains(body, `"tenants.manage"`) {
		t.Fatalf("default tenant only: %d %s", rec.Code, body)
	}
	var out dto.ConsoleManifest
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Menu == nil {
		t.Fatalf("manifest %s: %v", body, err)
	}
	if got := strings.Join(menuIDs(*out.Menu), " "); !strings.HasSuffix(got, "admin:api_keys,logs,settings") {
		t.Fatalf("admin menu without the offer = %s", got)
	}
}

// The API's name of the tenants page's offer is the menu's.
func TestTenantsOfferIsTheMenus(t *testing.T) {
	if tenantsOffer != menu.OfferTenants {
		t.Fatalf("tenantsOffer = %q, menu.OfferTenants = %q", tenantsOffer, menu.OfferTenants)
	}
}
