package extmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/app"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// writerModule owns one extension table and exposes routes that write through
// ExtensionTables.WriteAudited and Host.AppendAudit.
type writerModule struct {
	host *app.Host
}

func (*writerModule) Name() string { return "ledger" }

func (*writerModule) Migrations() store.MigrationSet {
	return store.MigrationSet{
		Namespace:   "ledger",
		TablePrefix: "ledger_",
		Migrations: []store.Migration{{
			Version: 1,
			Name:    "init",
			Apply: func(tx *gorm.DB) error {
				return tx.Exec("CREATE TABLE ledger_entries (id TEXT PRIMARY KEY, body TEXT NOT NULL)").Error
			},
		}},
	}
}

func (m *writerModule) Init(_ context.Context, h *app.Host) error {
	m.host = h
	h.MountAPI(m)
	return nil
}

func (m *writerModule) Routes(mt api.Mounter) {
	parseTenant := func(r *http.Request) uint {
		v, _ := strconv.ParseUint(r.URL.Query().Get("tenant_id"), 10, 32)
		return uint(v)
	}
	writeHandler := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		action := q.Get("action")
		if action == "" {
			action = "ledger.write"
		}
		id := q.Get("id")
		kind := q.Get("kind")
		if kind == "" && id != "" {
			kind = "ledger.entry"
		}
		err := m.host.Tables().WriteAudited(r.Context(), m.host.ModuleAudit(r.Context(), action), func(tx *gorm.DB) ([]store.ModuleObject, error) {
			if q.Get("noop") == "1" {
				return nil, nil
			}
			if id != "" {
				if err := tx.Exec("INSERT OR REPLACE INTO ledger_entries (id, body) VALUES (?, ?)", id, "ok").Error; err != nil {
					return nil, err
				}
			}
			return []store.ModuleObject{{Kind: kind, ID: id, Name: q.Get("name"), TenantID: parseTenant(r)}}, nil
		})
		if err != nil {
			status := http.StatusBadRequest
			var pe *messages.ProductError
			if errors.As(err, &pe) && pe.Code() == messages.ErrorTenantNotFound {
				status = http.StatusNotFound
			}
			api.WriteError(w, status, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	appendHandler := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		action := q.Get("action")
		if action == "" {
			action = "ledger.append"
		}
		result := q.Get("result")
		if result == "" {
			result = store.AuditResultOK
		}
		obj := store.ModuleObject{Kind: q.Get("kind"), ID: q.Get("id"), Name: q.Get("name"), TenantID: parseTenant(r)}
		if err := m.host.AppendAudit(r.Context(), store.ModuleEvent{
			Action: action, Object: obj, Result: result, Code: q.Get("code"),
		}); err != nil {
			api.WriteError(w, http.StatusBadRequest, err)
			return
		}
		if status, _ := strconv.Atoi(q.Get("status")); status != 0 {
			w.WriteHeader(status)
			return
		}
		w.WriteHeader(http.StatusOK)
	}

	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/ledger/write", Access: api.AccessAdmin, Scope: api.RouteScopeTenant, Action: "ledger.write", Community: true}, http.HandlerFunc(writeHandler))
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/ledger/append", Access: api.AccessAdmin, Scope: api.RouteScopeTenant, Action: "ledger.append", Community: true}, http.HandlerFunc(appendHandler))
	mt.Handle(api.RouteSpec{Method: http.MethodGet, Pattern: "/x/ledger/export", Access: api.AccessAdmin, Action: "ledger.export", Community: true, AIReadable: true}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := m.host.AppendAudit(r.Context(), store.ModuleEvent{
			Action: "ledger.export", Object: store.ModuleObject{Kind: "ledger.entry", ID: "mcp1", Name: "MCP1"}, Result: store.AuditResultOK,
		}); err != nil {
			api.WriteError(w, http.StatusBadRequest, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/ledger/public-write", Access: api.AccessPublic, Action: "ledger.public_write", Community: true}, http.HandlerFunc(writeHandler))
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/ledger/public-append", Access: api.AccessPublic, Action: "ledger.public_append", Community: true}, http.HandlerFunc(appendHandler))
}

type auditedWriterModule struct{ writerModule }

func (*auditedWriterModule) UsesAuditStore() {}

// Module audit writes (WriteAudited and Host.AppendAudit) derive actor and
// tenant from the request, preserve an agent's OnBehalfOf, act as the module
// in background goroutines and public routes, file into named tenants, and
// suppress route-level ok on both authenticated and public routes.
func TestModuleAuditWritesContract(t *testing.T) {
	mod := &auditedWriterModule{}
	e := testenv.NewOnDiskConfigured(t, func(cfg *app.Config) {
		cfg.Extensions = app.Extensions{Modules: []app.Module{mod}}
		cfg.TrustedProxies = "127.0.0.1"
	})
	st := e.Store()
	cap10 := func() *store.TenantLimit { return &store.TenantLimit{Max: 10} }
	if _, err := st.CreateTenant(t.Context(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), store.NewTenant{Slug: "second", Name: "Second"}, cap10); err != nil {
		t.Fatal(err)
	}
	admin := e.API(t)
	carol, _, err := st.InTenant(2).CreateExternalUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "carol", "acme", "sub-carol")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InTenant(2).GrantAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), carol.ID); err != nil {
		t.Fatal(err)
	}
	carolToken, _, err := st.InTenant(2).CreatePlatformToken(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), carol.ID, "carol-write", store.PlatformTokenWrite, nil)
	if err != nil {
		t.Fatal(err)
	}
	var adminUser store.User
	if err := st.DB().Where("username = ?", "admin").First(&adminUser).Error; err != nil {
		t.Fatal(err)
	}
	adminToken, _, err := st.InTenant(1).CreatePlatformToken(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), adminUser.ID, "admin-mcp", store.PlatformTokenWrite, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Turn MCP on so we can test an agent calling a module's write route.
	reqMCPOn, _ := http.NewRequest(http.MethodPut, e.URL()+"/api/v1/mcp/settings", strings.NewReader(`{"enabled":true}`))
	reqMCPOn.Header.Set("Authorization", "Bearer "+admin.Token)
	reqMCPOn.Header.Set("Content-Type", "application/json")
	respMCPOn, err := http.DefaultClient.Do(reqMCPOn)
	if err != nil {
		t.Fatal(err)
	}
	_ = respMCPOn.Body.Close()
	if respMCPOn.StatusCode != http.StatusOK {
		t.Fatalf("enable MCP = %d", respMCPOn.StatusCode)
	}

	if err := st.DB().Exec("DELETE FROM audit_events").Error; err != nil {
		t.Fatal(err)
	}

	post := func(bearer, path, xff string, body any) int {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, err := http.NewRequest(http.MethodPost, e.URL()+path, &buf)
		if err != nil {
			t.Fatal(err)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// 1. Authenticated session in default tenant: OnBehalfOf = "ledger", no route-level ok.
	if status := post(admin.Token, "/api/v1/x/ledger/write?id=e1&name=Entry1", "198.51.100.31", nil); status != http.StatusNoContent {
		t.Fatalf("admin write = %d", status)
	}
	// 2. Empty objects in WriteAudited => unchanged, zero events, no route-level ok.
	if status := post(admin.Token, "/api/v1/x/ledger/write?noop=1", "198.51.100.31", nil); status != http.StatusNoContent {
		t.Fatalf("noop write = %d", status)
	}
	// 3. Tenant 2 admin via platform token: filed in tenant 2, ActorKind = platform_token, OnBehalfOf = "ledger".
	if status := post(carolToken, "/api/v1/x/ledger/write?id=e2&name=Entry2", "198.51.100.32", nil); status != http.StatusNoContent {
		t.Fatalf("carol write = %d", status)
	}
	// 4. Platform admin naming tenant 2 explicitly: filed in tenant 2!
	if status := post(admin.Token, "/api/v1/x/ledger/write?id=e3&name=Entry3&tenant_id=2", "198.51.100.33", nil); status != http.StatusNoContent {
		t.Fatalf("named tenant write = %d", status)
	}
	// 5. Public route WriteAudited and AppendAudit: actor = extension "ledger", default tenant, suppresses route-level ok!
	if status := post("", "/api/v1/x/ledger/public-write?action=ledger.public_write&id=pub1&name=Pub1", "198.51.100.34", nil); status != http.StatusNoContent {
		t.Fatalf("public write = %d", status)
	}
	if status := post("", "/api/v1/x/ledger/public-append?action=ledger.public_append&kind=ledger.entry&id=pub2&name=Pub2", "198.51.100.35", nil); status != http.StatusOK {
		t.Fatalf("public append = %d", status)
	}
	// 6. AppendAudit with refused + HTTP 409: sets mark + notOK, no duplicate refusal and no route-level ok.
	if status := post(admin.Token, "/api/v1/x/ledger/append?action=ledger.check&kind=ledger.entry&id=r1&name=R1&result=refused&code=LEDGER_BUSY&status=409", "198.51.100.36", nil); status != http.StatusConflict {
		t.Fatalf("append refused = %d", status)
	}
	// 7. Module background goroutine (no request in ctx): actor = extension "ledger", empty addr/request_id, default and named tenant.
	if err := mod.host.Tables().WriteAudited(context.Background(), mod.host.ModuleAudit(context.Background(), "ledger.bg_write"), func(tx *gorm.DB) ([]store.ModuleObject, error) {
		return []store.ModuleObject{{Kind: "ledger.entry", ID: "bg1", Name: "BG1", TenantID: 2}},
			tx.Exec("INSERT INTO ledger_entries (id, body) VALUES ('bg1', 'bg')").Error
	}); err != nil {
		t.Fatal(err)
	}
	if err := mod.host.AppendAudit(context.Background(), store.ModuleEvent{
		Action: "ledger.bg_ping", Object: store.ModuleObject{Kind: "ledger.entry", ID: "bg2", Name: "BG2"}, Result: store.AuditResultOK,
	}); err != nil {
		t.Fatal(err)
	}
	// 8. MCP agent calling an AIReadable module route that appends an audit
	// event: OnBehalfOf stays "mcp" (kept in preference to "ledger")!
	mcpBody := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name":      "call_api",
			"arguments": map[string]any{"path": "/api/v1/x/ledger/export"},
		},
	}
	if status := post(adminToken, "/api/v1/mcp", "198.51.100.37", mcpBody); status != http.StatusOK {
		t.Fatalf("mcp read = %d", status)
	}

	got := allAuditEvents(t, st)
	type wantRow struct {
		tenant     uint
		actorKind  string
		actorName  string
		onBehalfOf string
		action     string
		objectKind string
		objectID   string
		result     string
		code       string
		clientAddr string
		hasReqID   bool
	}
	want := []wantRow{
		{1, auditlog.ActorSession, "admin", "ledger", "ledger.write", "ledger.entry", "e1", auditlog.ResultOK, "", "198.51.100.31", true},
		{2, auditlog.ActorPlatformToken, "carol", "ledger", "ledger.write", "ledger.entry", "e2", auditlog.ResultOK, "", "198.51.100.32", true},
		{2, auditlog.ActorSession, "admin", "ledger", "ledger.write", "ledger.entry", "e3", auditlog.ResultOK, "", "198.51.100.33", true},
		{1, auditlog.ActorExtension, "ledger", "", "ledger.public_write", "ledger.entry", "pub1", auditlog.ResultOK, "", "198.51.100.34", true},
		{1, auditlog.ActorExtension, "ledger", "", "ledger.public_append", "ledger.entry", "pub2", auditlog.ResultOK, "", "198.51.100.35", true},
		{1, auditlog.ActorSession, "admin", "ledger", "ledger.check", "ledger.entry", "r1", auditlog.ResultRefused, "LEDGER_BUSY", "198.51.100.36", true},
		{2, auditlog.ActorExtension, "ledger", "", "ledger.bg_write", "ledger.entry", "bg1", auditlog.ResultOK, "", "", false},
		{1, auditlog.ActorExtension, "ledger", "", "ledger.bg_ping", "ledger.entry", "bg2", auditlog.ResultOK, "", "", false},
		{1, auditlog.ActorPlatformToken, "admin", "mcp", "ledger.export", "ledger.entry", "mcp1", auditlog.ResultOK, "", "198.51.100.37", true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d:\n%+v", len(got), len(want), got)
	}
	for i, w := range want {
		ev := got[i]
		if ev.TenantID != w.tenant || ev.ActorKind != w.actorKind || ev.ActorName != w.actorName ||
			ev.OnBehalfOf != w.onBehalfOf || ev.Action != w.action ||
			ev.ObjectKind != w.objectKind || ev.ObjectID != w.objectID ||
			ev.Result != w.result || ev.Code != w.code ||
			ev.ClientAddr != w.clientAddr || (ev.RequestID != "") != w.hasReqID {
			t.Errorf("event %d:\n  got  %+v\n  want %+v", i, ev, w)
		}
		if w.clientAddr != "" && ev.PeerAddr != "127.0.0.1" {
			t.Errorf("event %d: peer_addr = %q, want 127.0.0.1", i, ev.PeerAddr)
		}
	}

	// Verify named-tenant event e3 is readable in tenant 2 and NOT in tenant 1.
	reader, err := st.AuditReader()
	if err != nil {
		t.Fatal(err)
	}
	t1Page, err := reader.Query(t.Context(), auditlog.Query{Scope: auditlog.Tenant(1), Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range t1Page.Events {
		if ev.ObjectID == "e3" || ev.ObjectID == "bg1" {
			t.Errorf("tenant 2 event %s leaked into tenant 1 read", ev.ObjectID)
		}
	}
}

// On a server without audit enabled, prefix and tenant checks still apply on
// WriteAudited and AppendAudit, valid WriteAudited still writes the module's
// table, and no audit_events table is created.
func TestModuleAuditWritesWithAuditOff(t *testing.T) {
	mod := &writerModule{}
	e := testenv.NewOnDiskConfigured(t, func(cfg *app.Config) {
		cfg.Extensions = app.Extensions{Modules: []app.Module{mod}}
	})
	st := e.Store()

	// Bad action, bad kind, unknown tenant are still refused.
	if err := mod.host.AppendAudit(context.Background(), store.ModuleEvent{Action: "users.create", Result: store.AuditResultOK}); err == nil || !strings.Contains(err.Error(), "ledger") {
		t.Fatalf("bad action with audit off = %v", err)
	}
	var pe *messages.ProductError
	if err := mod.host.AppendAudit(context.Background(), store.ModuleEvent{
		Action: "ledger.save", Object: store.ModuleObject{Kind: "other.item", ID: "1"}, Result: store.AuditResultOK,
	}); !errors.As(err, &pe) || pe.Code() != messages.ErrorAuditObjectKindNotOwned {
		t.Fatalf("bad kind with audit off = %v", err)
	}
	if err := mod.host.AppendAudit(context.Background(), store.ModuleEvent{
		Action: "ledger.save", Object: store.ModuleObject{Kind: "ledger.entry", ID: "1", TenantID: 999}, Result: store.AuditResultOK,
	}); !errors.As(err, &pe) || pe.Code() != messages.ErrorTenantNotFound {
		t.Fatalf("unknown tenant with audit off = %v", err)
	}

	// Valid WriteAudited writes the table; AppendAudit succeeds; no audit table.
	if err := mod.host.Tables().WriteAudited(context.Background(), mod.host.ModuleAudit(context.Background(), "ledger.save"), func(tx *gorm.DB) ([]store.ModuleObject, error) {
		return []store.ModuleObject{{Kind: "ledger.entry", ID: "off1", Name: "Off1"}},
			tx.Exec("INSERT INTO ledger_entries (id, body) VALUES ('off1', 'ok')").Error
	}); err != nil {
		t.Fatalf("WriteAudited with audit off = %v", err)
	}
	if err := mod.host.AppendAudit(context.Background(), store.ModuleEvent{
		Action: "ledger.ping", Object: store.ModuleObject{Kind: "ledger.entry", ID: "off1", Name: "Off1"}, Result: store.AuditResultOK,
	}); err != nil {
		t.Fatalf("AppendAudit with audit off = %v", err)
	}
	var n int64
	if err := st.DB().Raw("SELECT COUNT(*) FROM ledger_entries WHERE id = 'off1'").Scan(&n).Error; err != nil || n != 1 {
		t.Fatalf("ledger_entries count = %d, %v", n, err)
	}
	if st.DB().Migrator().HasTable("audit_events") {
		t.Fatal("audit-off server created audit_events table")
	}
}
