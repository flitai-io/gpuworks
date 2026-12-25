package extmodule

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/app"
	"gpuworks.ai/gpuworks/internal/server/auditaccess"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// readerModule shows what the Host's audit reads answer. Its routes let every
// account through, so that what is refused is refused by the Host. POST note
// leaves the event the core records for a route's success.
type readerModule struct{ host *app.Host }

func (*readerModule) Name() string { return "reader" }

func (m *readerModule) Init(_ context.Context, h *app.Host) error {
	m.host = h
	h.MountAPI(m)
	return nil
}

func (m *readerModule) Routes(mt api.Mounter) {
	filter := func(r *http.Request) (auditaccess.PlatformFilter, string, int) {
		q := r.URL.Query()
		tenant, _ := strconv.ParseUint(q.Get("tenant_id"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		return auditaccess.PlatformFilter{TenantFilter: auditaccess.TenantFilter{Action: q.Get("action")}, TenantID: uint(tenant)}, q.Get("cursor"), limit
	}
	answer := func(w http.ResponseWriter, events any, next string, err error) {
		if err != nil {
			status := http.StatusInternalServerError
			var product *messages.ProductError
			if errors.As(err, &product) {
				switch product.Code() {
				case messages.ErrorFieldInvalid:
					status = http.StatusBadRequest
				case messages.ErrorActionNotAllowed:
					status = http.StatusForbidden
				case messages.ErrorAuditNotEnabled:
					status = http.StatusConflict
				}
			}
			api.WriteReadError(w, status, err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"events": events, "next": next})
	}
	route := func(method, path string, h http.HandlerFunc) {
		mt.Handle(api.RouteSpec{Method: method, Pattern: "/x/reader/" + path, Action: "reader." + path, Community: true, Scope: api.RouteScopeTenant}, h)
	}
	route(http.MethodPost, "note", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	route(http.MethodGet, "events", func(w http.ResponseWriter, r *http.Request) {
		f, cursor, limit := filter(r)
		events, next, err := m.host.AuditEvents(r.Context(), f.TenantFilter, cursor, limit)
		answer(w, events, next, err)
	})
	route(http.MethodGet, "platform", func(w http.ResponseWriter, r *http.Request) {
		f, cursor, limit := filter(r)
		events, next, err := m.host.QueryAuditEventsPlatform(r.Context(), f, cursor, limit)
		answer(w, events, next, err)
	})
}

// auditedReader is readerModule in a build that keeps audit events.
type auditedReader struct{ readerModule }

func (*auditedReader) UsesAuditStore() {}

type auditPage struct {
	Events []map[string]any `json:"events"`
	Next   string           `json:"next"`
}

// events is the page a module's route shows, newest first, each event as
// "actor action object".
func (sv *gateServer) events(t *testing.T, bearer, path string) (auditPage, []string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, sv.url+"/api/v1/x/reader/"+path, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var page auditPage
	if err := json.Unmarshal(raw, &page); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, resp.StatusCode, raw)
	}
	lines := []string{}
	for _, e := range page.Events {
		object, _ := e["object_name"].(string)
		lines = append(lines, strings.TrimSpace(e["actor_name"].(string)+" "+e["action"].(string)+" "+object))
	}
	return page, lines
}

func wantHostReadRefused(t *testing.T, host *app.Host, code string) {
	t.Helper()
	_, _, tenant := host.AuditEvents(context.Background(), auditaccess.TenantFilter{}, "", 0)
	_, _, platform := host.QueryAuditEventsPlatform(context.Background(), auditaccess.PlatformFilter{}, "", 0)
	for _, err := range []error{tenant, platform} {
		var product *messages.ProductError
		if !errors.As(err, &product) || product.Code() != code || product.Params()["read"] != "audit_events" {
			t.Errorf("a read without a request = %v, want %s", err, code)
		}
	}
}

// Through a module's route, an administrator of either tenant reads the audit
// events of its own tenant only, a platform administrator's name, address and
// credential reference included; all tenants are read by a platform
// administrator alone; a member reads nothing. Without a request the Host
// refuses both reads, and a storage that fails reaches the module's client as a
// 503 it may send again.
//
//	go test -tags tenantguard -run TestAnAdministratorReadsTheAuditEventsOfItsTenant ./internal/testenv/extmodule/
func TestAnAdministratorReadsTheAuditEventsOfItsTenant(t *testing.T) {
	mod := &auditedReader{}
	sv := newGateSite(t, mod).boot()
	st := sv.a.Store()
	tokens := secondTenantTokens(t, st)
	var carol store.User
	if err := st.DB().Where("username = ?", "carol").First(&carol).Error; err != nil {
		t.Fatal(err)
	}
	readOnly, _, err := st.InTenant(2).CreatePlatformToken(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), carol.ID, "carol-reads", "read", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Clear setup events (seed/login/tokens) so the read assertions below pin
	// the exact two module notes and the cross-tenant admin event.
	if err := st.DB().Exec("DELETE FROM audit_events").Error; err != nil {
		t.Fatal(err)
	}
	for _, bearer := range []string{sv.admin, tokens["carol"]} {
		if got := sv.answer(t, bearer, http.MethodPost, "/api/v1/x/reader/note"); got != "204 -" {
			t.Fatalf("note = %s", got)
		}
	}
	// What a platform administrator does to an account of tenant 2 is in the
	// record of tenant 2. No core route files such an event yet, so its row is
	// the one of the administrator's note, with address and credential as the
	// server recorded them, behind a proxy and about carol.
	var notes []store.AuditEvent
	if err := st.DB().Order("id").Find(&notes).Error; err != nil || len(notes) != 2 {
		t.Fatalf("%d events, %v; want the two notes", len(notes), err)
	}
	row, last := notes[0], notes[1]
	kind, id, name, proxy := "user", strconv.FormatUint(uint64(carol.ID), 10), carol.Username, "192.0.2.10"
	row.ID, row.At, row.TenantID, row.Action = last.ID+1, last.At+1, 2, "users.manage"
	row.ObjectKind, row.ObjectID, row.ObjectName, row.PeerAddr = &kind, &id, &name, &proxy
	if err := st.DB().Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.ClientAddr == nil || row.CredentialRef == nil {
		t.Fatalf("the administrator's event has no address or credential: %+v", row)
	}

	if _, got := sv.events(t, sv.admin, "events"); !slices.Equal(got, []string{"admin reader.note"}) {
		t.Errorf("the default tenant's administrator read %q", got)
	}
	for name, bearer := range map[string]string{"write": tokens["carol"], "read-only": readOnly} {
		page, got := sv.events(t, bearer, "events")
		if !slices.Equal(got, []string{"admin users.manage carol", "carol reader.note"}) {
			t.Fatalf("tenant 2's administrator read %q with a %s token", got, name)
		}
		byAdmin := page.Events[0]
		if byAdmin["client_addr"] != *row.ClientAddr || byAdmin["credential_ref"] != *row.CredentialRef {
			t.Errorf("the platform administrator's event = %v, want address and credential reference", byAdmin)
		}
		for _, field := range []string{"tenant_id", "peer_addr"} {
			if _, there := byAdmin[field]; there {
				t.Errorf("a tenant's event has %s: %v", field, byAdmin)
			}
		}
	}

	page, got := sv.events(t, sv.admin, "platform")
	if !slices.Equal(got, []string{"admin users.manage carol", "carol reader.note", "admin reader.note"}) ||
		page.Events[0]["tenant_id"] != float64(2) || page.Events[0]["peer_addr"] != "192.0.2.10" || page.Events[2]["tenant_id"] != float64(1) {
		t.Errorf("the platform administrator read %q: %v", got, page.Events)
	}
	if _, got := sv.events(t, sv.admin, "platform?tenant_id=2&action=reader.note"); !slices.Equal(got, []string{"carol reader.note"}) {
		t.Errorf("tenant 2's notes on the platform = %q", got)
	}
	first, _ := sv.events(t, tokens["carol"], "events?limit=1")
	if _, got := sv.events(t, tokens["carol"], "events?limit=1&cursor="+first.Next); first.Next == "" || !slices.Equal(got, []string{"carol reader.note"}) {
		t.Errorf("the second page = %q", got)
	}

	for _, c := range []struct{ who, bearer, path, want string }{
		{"a member", tokens["dave"], "events", "403 ACTION_NOT_ALLOWED audit.read"},
		{"a member", tokens["dave"], "platform", "403 ACTION_NOT_ALLOWED audit.read"},
		{"a member of the default tenant", sv.member, "events", "403 ACTION_NOT_ALLOWED audit.read"},
		{"a tenant's administrator", tokens["carol"], "platform", "403 ACTION_NOT_ALLOWED audit.read"},
		{"a tenant's administrator with its own tenant", tokens["carol"], "platform?tenant_id=2", "403 ACTION_NOT_ALLOWED audit.read"},
		{"too long a page", tokens["carol"], "events?limit=201", "400 FIELD_INVALID"},
		{"the default tenant's cursor", sv.admin, "events?limit=1&cursor=" + first.Next, "400 FIELD_INVALID"},
		{"an action of all tenants", sv.admin, "platform?action=reader.note", "400 FIELD_INVALID"},
	} {
		if got := sv.answer(t, c.bearer, http.MethodGet, "/api/v1/x/reader/"+c.path); got != c.want {
			t.Errorf("%s: %s = %s, want %s", c.who, c.path, got, c.want)
		}
	}
	wantHostReadRefused(t, mod.host, messages.ErrorHostReadCallerRequired)
	if got := mod.host.AuditStorage(); !got.Kept || got.Capabilities != (auditlog.Capabilities{Transactional: true, Chain: true, TrimBySize: true}) {
		t.Errorf("storage = %+v", got)
	}

	if err := st.DB().Exec("ALTER TABLE audit_events RENAME TO audit_events_away").Error; err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"events", "platform"} {
		req, _ := http.NewRequest(http.MethodGet, sv.url+"/api/v1/x/reader/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+sv.admin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var body struct {
			Code  string `json:"code"`
			Retry bool   `json:"retry"`
		}
		_ = json.Unmarshal(raw, &body)
		if resp.StatusCode != http.StatusServiceUnavailable || body.Code != messages.ErrorServiceUnavailable || !body.Retry || resp.Header.Get("Retry-After") == "" || strings.Contains(string(raw), "audit_events") {
			t.Errorf("%s with a broken storage = %d %s, Retry-After %q; want a retryable 503 that names no table", path, resp.StatusCode, raw, resp.Header.Get("Retry-After"))
		}
	}
}

// A build that keeps no audit events says so, after it has checked the caller.
// Its administrators have the right all the same, and nothing in the console
// shows it: the manifest has no entry for it, and no page of the core names the
// right or the texts of the events.
//
//	go test -tags tenantguard -run TestWithoutAuditTheReadsSaySoAndTheConsoleShowsNothing ./internal/testenv/extmodule/
func TestWithoutAuditTheReadsSaySoAndTheConsoleShowsNothing(t *testing.T) {
	mod := &readerModule{}
	sv := newGateSite(t, mod).boot()
	tokens := secondTenantTokens(t, sv.a.Store())
	for _, c := range []struct{ who, bearer, path, want string }{
		{"a tenant's administrator", tokens["carol"], "events", "409 AUDIT_NOT_ENABLED"},
		{"the platform administrator", sv.admin, "events", "409 AUDIT_NOT_ENABLED"},
		{"the platform administrator", sv.admin, "platform", "409 AUDIT_NOT_ENABLED"},
		{"a member", tokens["dave"], "events", "403 ACTION_NOT_ALLOWED audit.read"},
		{"a tenant's administrator", tokens["carol"], "platform", "403 ACTION_NOT_ALLOWED audit.read"},
	} {
		if got := sv.answer(t, c.bearer, http.MethodGet, "/api/v1/x/reader/"+c.path); got != c.want {
			t.Errorf("%s: %s = %s, want %s", c.who, c.path, got, c.want)
		}
	}
	wantHostReadRefused(t, mod.host, messages.ErrorHostReadCallerRequired)
	if got := mod.host.AuditStorage(); got != (auditaccess.StorageInfo{}) {
		t.Errorf("storage = %+v, want none", got)
	}

	req, _ := http.NewRequest(http.MethodGet, sv.url+"/api/v1/console/manifest", nil)
	req.Header.Set("Authorization", "Bearer "+tokens["carol"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var manifest struct {
		Actions                []string
		Nav, Features, Banners []any
	}
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(manifest.Actions, "audit.read") || len(manifest.Nav)+len(manifest.Features)+len(manifest.Banners) != 0 {
		t.Errorf("manifest = %+v, want the right and nothing shown", manifest)
	}
	sources := 0
	err = filepath.WalkDir(filepath.Join("..", "..", "..", "ui", "src"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".ts" && filepath.Ext(path) != ".tsx" {
			return err
		}
		sources++
		raw, err := os.ReadFile(path)
		for _, name := range []string{"audit.read", "auditEvents"} {
			if strings.Contains(string(raw), name) {
				t.Errorf("%s names %s, which only a module's page may show", path, name)
			}
		}
		return err
	})
	if err != nil || sources == 0 {
		t.Fatalf("read %d console sources, %v", sources, err)
	}
}
