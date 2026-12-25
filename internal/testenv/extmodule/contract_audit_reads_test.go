package extmodule

import (
	"context"
	"encoding/json"
	"errors"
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
	"gpuworks.ai/gpuworks/internal/server/messages"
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
