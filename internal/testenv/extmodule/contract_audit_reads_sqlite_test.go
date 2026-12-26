//go:build !linux || !dqlite

package extmodule

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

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
