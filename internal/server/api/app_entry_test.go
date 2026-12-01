package api

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// dialTunnel reaches every node's loopback at one test server, as the hub's
// tunnel reaches the instance's web port.
type dialTunnel struct{ addr string }

func (d dialTunnel) OpenTunnel(ctx context.Context, _, _ string) (net.Conn, error) {
	var dialer net.Dialer
	return dialer.DialContext(ctx, "tcp", d.addr)
}

// appsPathApp is a trusted-able app whose interface works below a base path.
const appsPathApp = "name: notes\nx-gpuworks:\n  schema: 2\n  title: {en: Notes, zh: 笔记}\n  description: {en: N, zh: 记}\n" +
	"services:\n  web:\n    image: example/notes:1\n" +
	"    environment:\n      BASE: ${GPUWORKS_BASE_PATH:-/}\n      SECRET: ${GPUWORKS_IDENTITY_SECRET:-}\n" +
	"    x-gpuworks:\n      web: {base_path: true}\n"

// cookieSession signs username in and returns the session cookie the
// console's login sets.
func cookieSession(t *testing.T, st *store.Store, username string) *http.Cookie {
	t.Helper()
	var user store.User
	if err := st.DB().Where("username = ?", username).First(&user).Error; err != nil {
		t.Fatal(err)
	}
	raw, _, err := st.CreateManagementSession(&user, time.Hour, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: managementCookie, Value: raw}
}

func (r *appsRig) create(t *testing.T, compose string, trusted bool) map[string]any {
	t.Helper()
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(compose, trusted)); rec.Code/100 != 2 {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	name := strings.TrimPrefix(strings.SplitN(compose, "\n", 2)[0], "name: ")
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances", `{"app":"`+name+`","node_uuid":"`+r.node.UUID+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var inst map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &inst); err != nil {
		t.Fatal(err)
	}
	return inst
}

// /app/<name>/ is for a signed-in administrator, by the session cookie: a
// browser without one is sent to sign in, anything else is refused; the
// app gets the request below its prefix with an identity and without the
// console's credentials.
func TestAppPathEntry(t *testing.T) {
	seen := make(chan *http.Request, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(context.Background())
		_, _ = io.WriteString(w, "notes page")
	}))
	t.Cleanup(upstream.Close)
	r := newAppsRigWith(t, nil, dialTunnel{addr: upstream.Listener.Addr().String()})
	inst := r.create(t, appsPathApp, true)
	id := inst["id"].(string)
	if inst["entry_mode"] != "path" || inst["entry_path"] != "/app/notes/" || inst["entry_port"] != float64(0) {
		t.Fatalf("instance = %v", inst)
	}
	admin := cookieSession(t, r.st, "admin")
	viewer := cookieSession(t, r.st, "viewer")

	send := func(method, path string, header http.Header, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		for k, v := range header {
			req.Header[k] = v
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, req)
		return rec
	}
	html := http.Header{"Accept": {"text/html,application/xhtml+xml"}}

	// Who may come in.
	if rec := send(http.MethodGet, "/app/notes/docs?q=1", html); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login?next=%2Fapp%2Fnotes%2Fdocs%3Fq%3D1" {
		t.Fatalf("browser without a session: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"fetch without a session":        send(http.MethodGet, "/app/notes/api", nil),
		"post without a session":         send(http.MethodPost, "/app/notes/api", html),
		"a bearer token only":            send(http.MethodGet, "/app/notes/api", http.Header{"Authorization": {"Bearer " + r.session}}),
		"a session cookie of no session": send(http.MethodGet, "/app/notes/", nil, &http.Cookie{Name: managementCookie, Value: strings.Repeat("a", 64)}),
	} {
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), ErrorAuthenticationRequired) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := send(http.MethodGet, "/app/notes/", html, viewer); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ErrorAdministratorRequired) {
		t.Fatalf("viewer: %d %s", rec.Code, rec.Body)
	}
	if len(seen) != 0 {
		t.Fatal("a refused request reached the app")
	}

	// What there is to serve.
	if rec := send(http.MethodGet, "/app/notes?x=1", html, admin); rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/app/notes/?x=1" {
		t.Fatalf("bare name: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := send(http.MethodGet, "/app/nobody/", html, admin); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown instance: %d", rec.Code)
	}
	if rec := send(http.MethodGet, "/app/notes/", html, admin); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("pending instance: %d %s", rec.Code, rec.Body)
	}
	if err := r.st.ApplyAppStatuses([]approw.StatusReport{{NodeID: r.node.ID, Status: proto.AppStatus{ID: id, State: proto.AppRunning, Generation: 1}}}); err != nil {
		t.Fatal(err)
	}
	rec := send(http.MethodGet, "/app/notes/docs?q=1",
		http.Header{"Authorization": {"Bearer app-token"}, appentry.IdentityHeader: {"forged"}},
		admin, &http.Cookie{Name: "notes_pref", Value: "wide"})
	if rec.Code != http.StatusOK || rec.Body.String() != "notes page" {
		t.Fatalf("running: %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("X-Frame-Options") != "" || !strings.HasPrefix(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'") {
		t.Fatalf("framing headers %v", rec.Header())
	}
	up := <-seen
	if up.URL.Path != "/app/notes/docs" || up.URL.RawQuery != "q=1" || up.Header.Get("Cookie") != "notes_pref=wide" || up.Header.Get("Authorization") != "" {
		t.Fatalf("upstream got %s %v", up.URL, up.Header)
	}
	id2, err := appentry.VerifyIdentity(up.Header.Get(appentry.IdentityHeader), appentry.NewIdentityKeys(appsTestMaster).Secret(id), time.Now())
	if err != nil || id2.Username != "admin" || id2.Role != "admin" || id2.Instance != "notes" {
		t.Fatalf("identity %+v, %v", id2, err)
	}
}

// The ticket opens an instance in entry mode port; the instance takes a
// port of the pool when created, and an instance of another mode or a
// server without a pool is refused.
func TestAppTicket(t *testing.T) {
	r := newAppsRigWith(t, []int{28801}, nil)
	inst := r.create(t, appsWebApp, false)
	id := inst["id"].(string)
	if inst["entry_mode"] != "port" || inst["entry_port"] != float64(28801) || inst["entry_path"] != "" {
		t.Fatalf("instance = %v", inst)
	}
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances/"+id+"/ticket", "")
	var ticket struct {
		URL       string `json:"url"`
		EntryPort int    `json:"entry_port"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &ticket) != nil || ticket.EntryPort != 28801 ||
		!strings.HasPrefix(ticket.URL, "http://example.com:28801/?gpuworks_ticket=") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("ticket: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances/app-00000000dead/ticket", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("missing instance: %d %s", rec.Code, rec.Body)
	}
	path := r.create(t, appsPathApp, true)
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances/"+path["id"].(string)+"/ticket", ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "APP_ENTRY_NOT_PORT") {
		t.Fatalf("path instance: %d %s", rec.Code, rec.Body)
	}

	t.Run("without a pool", func(t *testing.T) {
		off := newAppsRig(t)
		inst := off.create(t, appsWebApp, false)
		if inst["entry_port"] != float64(0) {
			t.Fatalf("without a pool = %v", inst["entry_port"])
		}
		if rec := off.do(off.session, http.MethodPost, "/api/v1/app-instances/"+inst["id"].(string)+"/ticket", ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "APP_ENTRY_NOT_CONFIGURED") {
			t.Fatalf("no pool: %d %s", rec.Code, rec.Body)
		}
	})
}
