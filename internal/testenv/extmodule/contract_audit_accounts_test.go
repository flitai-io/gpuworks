//go:build !linux || !dqlite

package extmodule

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/accounts"
	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/app"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// auditedConnector is an identity connector that also enables audit events,
// with routes that exercise Host.AccountsFor(ctx), Host.Accounts() (the old
// signature), CompleteSignIn, FinishSignIn, RefuseSignIn, and public POST
// callbacks.
type auditedConnector struct {
	name string
	host *app.Host
}

func (m *auditedConnector) Name() string    { return m.name }
func (m *auditedConnector) UsesAuditStore() {}

func (m *auditedConnector) Init(_ context.Context, h *app.Host) error {
	m.host = h
	if err := h.DeclareIdentitySources("acme"); err != nil {
		return err
	}
	h.MountAPI(m)
	return h.OfferSignIn(app.SignInEntry{Source: "acme", Label: "Acme ID", Start: "/x/" + m.name + "/start"})
}

func (m *auditedConnector) Routes(mt api.Mounter) {
	// Authenticated admin route using AccountsFor(r.Context()): its operations
	// suppress the route-level ok event.
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/" + m.name + "/sync", Access: api.AccessAdmin, Action: m.name + ".sync", Community: true},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			acc := m.host.AccountsFor(r.Context())
			if q.Get("legacy") == "1" {
				acc = m.host.Accounts()
			}
			if in := q.Get("in"); in != "" {
				id, _ := strconv.ParseUint(in, 10, 32)
				if q.Get("in_first") == "1" {
					if q.Get("legacy") == "1" {
						acc = m.host.Accounts().In(uint(id))
					} else if o, ok := api.RequestOrigin(r.Context()); ok {
						acc = m.host.Accounts().In(uint(id)).ForRequest(o)
					}
				} else {
					acc = acc.In(uint(id))
				}
			}
			var err error
			switch q.Get("op") {
			case "upsert":
				_, err = acc.Upsert("acme", q.Get("subject"), accounts.Profile{Username: q.Get("username"), DisplayName: q.Get("display_name")})
			case "disable":
				err = acc.Disable("acme", q.Get("subject"))
			case "enable":
				err = acc.Enable("acme", q.Get("subject"))
			case "lock":
				err = acc.Lock("acme", q.Get("subject"), nil, store.LockReasonPolicy)
			case "unlock":
				err = acc.Unlock("acme", q.Get("subject"))
			case "revoke":
				_, err = acc.RevokeSessions("acme", q.Get("subject"))
			}
			if err != nil {
				api.WriteError(w, http.StatusConflict, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))

	// Public POST callback (like SAML) using AccountsFor(r.Context()).
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/" + m.name + "/callback", Access: api.AccessPublic, Action: m.name + ".callback", Community: true, SignIn: true},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			acc := m.host.AccountsFor(r.Context())
			if in := q.Get("in"); in != "" {
				id, _ := strconv.ParseUint(in, 10, 32)
				acc = acc.In(uint(id))
			}
			profile := accounts.Profile{Username: q.Get("username"), DisplayName: q.Get("display_name")}
			if q.Get("refuse") == "1" {
				m.host.RefuseSignIn(w, r, "acme", errors.New("provider rejected"))
				return
			}
			if q.Get("outcome_only") == "1" {
				var out accounts.SignInOutcome
				if q.Get("linked_only") == "1" {
					out = acc.OutcomeWithoutProvisioning("acme", q.Get("subject"), profile, q.Get("handle"))
				} else {
					out = acc.Outcome("acme", q.Get("subject"), profile, q.Get("handle"))
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"ticket": out.Ticket(), "refusal": out.Refusal()})
				return
			}
			var out accounts.SignInOutcome
			if q.Get("linked_only") == "1" {
				out = acc.OutcomeWithoutProvisioning("acme", q.Get("subject"), profile, q.Get("handle"))
			} else {
				out = acc.Outcome("acme", q.Get("subject"), profile, q.Get("handle"))
			}
			m.host.FinishSignIn(w, r, "acme", out)
		}))

	// Public GET start route using CompleteSignIn (which uses AccountsFor).
	mt.Handle(api.RouteSpec{Method: http.MethodGet, Pattern: "/x/" + m.name + "/start", Access: api.AccessPublic, Action: m.name + ".start", Community: true, SignIn: true},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Get("refuse") == "1" {
				m.host.RefuseSignIn(w, r, "acme", errors.New("provider rejected"))
				return
			}
			profile := accounts.Profile{Username: q.Get("username"), DisplayName: q.Get("display_name")}
			if in := q.Get("in"); in != "" {
				id, _ := strconv.ParseUint(in, 10, 32)
				acc := m.host.AccountsFor(r.Context()).In(uint(id))
				if q.Get("linked_only") == "1" {
					m.host.FinishSignIn(w, r, "acme", acc.OutcomeWithoutProvisioning("acme", q.Get("subject"), profile, q.Get("handle")))
					return
				}
				m.host.FinishSignIn(w, r, "acme", acc.Outcome("acme", q.Get("subject"), profile, q.Get("handle")))
				return
			}
			if q.Get("linked_only") == "1" {
				m.host.FinishSignIn(w, r, "acme", m.host.AccountsFor(r.Context()).OutcomeWithoutProvisioning("acme", q.Get("subject"), profile, q.Get("handle")))
				return
			}
			m.host.CompleteSignIn(w, r, "acme", q.Get("subject"), profile, q.Get("handle"))
		}))
}

func allAuditEvents(t *testing.T, st *store.Store) []auditlog.Event {
	t.Helper()
	reader, err := st.AuditReader()
	if err != nil {
		t.Fatal(err)
	}
	page, err := reader.Query(t.Context(), auditlog.Query{Scope: auditlog.AllTenants(), Order: auditlog.OldestFirst, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	return page.Events
}

func assertNoSentinelInEvents(t *testing.T, events []auditlog.Event, sentinels ...string) {
	t.Helper()
	for _, ev := range events {
		for _, s := range sentinels {
			for _, col := range []string{ev.ActorName, ev.OnBehalfOf, ev.Action, ev.ObjectKind, ev.ObjectID, ev.ObjectName, ev.Code, ev.RequestID, ev.ClientAddr, ev.PeerAddr, ev.CredentialRef} {
				if strings.Contains(col, s) {
					t.Errorf("sentinel %q leaked into column %q of event %+v", s, col, ev)
				}
			}
		}
	}
}

// Host account operations append exact extension audit events with and without
// a request, suppress route-level ok when called through AccountsFor (while the
// old Accounts() signature still works and gets route-level ok), write nothing
// on a no-op directory sync, roll back with the write on main storage, and
// never store external subjects.
func TestHostAccountOperationsAppendAuditEvents(t *testing.T) {
	const subReq = "sub-secret-req-12345"
	const subBG = "sub-secret-bg-67890"
	mod := &auditedConnector{name: "corp"}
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

	// Clear setup events so assertions inspect only our operations.
	if err := st.DB().Exec("DELETE FROM audit_events").Error; err != nil {
		t.Fatal(err)
	}

	postSync := func(query, reqID, xff string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, e.URL()+"/api/v1/x/corp/sync?"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+admin.Token)
		if reqID != "" {
			req.Header.Set("X-Request-ID", reqID)
		}
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("POST sync?%s = %d, want 204", query, resp.StatusCode)
		}
	}

	// 1. Operations through AccountsFor(ctx) behind a trusted proxy: each
	// records its own event with origin and suppresses route-level ok.
	postSync("op=upsert&in=2&subject="+subReq+"&username=carol&display_name=Carol", "req-sync-1", "198.51.100.11")
	got := allAuditEvents(t, st)
	if len(got) != 1 || got[0].Action != auth.AuditUserCreate || got[0].TenantID != 2 ||
		got[0].ActorKind != auditlog.ActorExtension || got[0].ActorName != "corp" ||
		got[0].ObjectKind != "user" || got[0].ObjectName != "carol" ||
		got[0].RequestID == "" || got[0].ClientAddr != "198.51.100.11" || got[0].PeerAddr != "127.0.0.1" {
		t.Fatalf("AccountsFor create = %+v", got)
	}

	// No-op sync through AccountsFor: writes zero events and no route-level ok.
	postSync("op=upsert&in=2&subject="+subReq+"&username=carol&display_name=Carol", "req-sync-noop", "198.51.100.11")
	if len(allAuditEvents(t, st)) != 1 {
		t.Fatalf("no-op upsert wrote events: %+v", allAuditEvents(t, st))
	}

	// Rename + display name in one Upsert with In-before-ForRequest order: two events, no route-level ok.
	postSync("op=upsert&in=2&in_first=1&subject="+subReq+"&username=carol2&display_name=Carol+Two", "req-sync-2", "198.51.100.12")
	got = allAuditEvents(t, st)
	if len(got) != 3 || got[1].Action != auth.AuditUserRename || got[2].Action != auth.AuditUserSetDisplayName ||
		got[1].ClientAddr != "198.51.100.12" || got[2].ClientAddr != "198.51.100.12" {
		t.Fatalf("rename + display_name = %+v", got[1:])
	}

	// Disable, repeat disable (no-op), enable, lock, unlock, revoke (no sessions -> no-op, with session -> auth.sign_out).
	postSync("op=disable&in=2&subject="+subReq, "req-dis", "198.51.100.13")
	postSync("op=disable&in=2&subject="+subReq, "req-dis-noop", "198.51.100.13")
	postSync("op=enable&in=2&subject="+subReq, "req-en", "198.51.100.13")
	postSync("op=lock&in=2&subject="+subReq, "req-lck", "198.51.100.13")
	postSync("op=unlock&in=2&subject="+subReq, "req-unl", "198.51.100.13")
	postSync("op=revoke&in=2&subject="+subReq, "req-rev-0", "198.51.100.13")

	carol, _, err := st.InTenant(2).LinkedAccount("acme", subReq)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateManagementSession(t.Context(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), carol, time.Hour, time.Hour); err != nil {
		t.Fatal(err)
	}
	postSync("op=revoke&in=2&subject="+subReq, "req-rev-1", "198.51.100.13")

	got = allAuditEvents(t, st)
	var actions []string
	for _, ev := range got {
		if ev.Action != "tests.prepare" {
			actions = append(actions, ev.Action)
		}
	}
	wantActions := []string{
		auth.AuditUserCreate, auth.AuditUserRename, auth.AuditUserSetDisplayName,
		auth.AuditUserDisable, auth.AuditUserEnable, auth.AuditUserLock, auth.AuditUserUnlock, auth.AuditSignOut,
	}
	if !slices.Equal(actions, wantActions) {
		t.Fatalf("AccountsFor actions = %v, want %v", actions, wantActions)
	}

	// 2. Old signature Accounts() inside a route still compiles & works:
	// records its event without address, and the route also gets route-level ok.
	had := len(allAuditEvents(t, st))
	postSync("op=disable&in=2&legacy=1&subject="+subReq, "req-legacy", "198.51.100.14")
	got = allAuditEvents(t, st)[had:]
	if len(got) != 2 || got[0].Action != auth.AuditUserDisable || got[0].ClientAddr != "" || got[0].RequestID != "" ||
		got[1].Action != "corp.sync" || got[1].ActorKind != auditlog.ActorSession || got[1].ClientAddr != "198.51.100.14" {
		t.Fatalf("legacy Accounts() inside route = %+v", got)
	}

	// 3. Background sync without a request (mod.host.Accounts()): records event
	// with empty address/request id; no-op background sync writes nothing.
	had = len(allAuditEvents(t, st))
	if _, err := mod.host.Accounts().Upsert("acme", subBG, accounts.Profile{Username: "bguser", DisplayName: "BG"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mod.host.Accounts().Upsert("acme", subBG, accounts.Profile{Username: "bguser", DisplayName: "BG"}); err != nil {
		t.Fatal(err)
	}
	got = allAuditEvents(t, st)[had:]
	if len(got) != 1 || got[0].Action != auth.AuditUserCreate || got[0].ActorKind != auditlog.ActorExtension || got[0].ActorName != "corp" ||
		got[0].TenantID != 1 || got[0].ClientAddr != "" || got[0].RequestID != "" {
		t.Fatalf("background Accounts() = %+v", got)
	}

	assertNoSentinelInEvents(t, allAuditEvents(t, st), subReq, subBG)
}

// Every row of the refused connector sign-in table (design section 2.8) is
// recorded with exact actor, object, tenant, action and proxy-resolved address
// on public routes, without leaking subject or proposed username, and without
// adding a route-level ok; non-table failures leave nothing.
func TestRefusedConnectorSignIns(t *testing.T) {
	const (
		subSentinel      = "sub-refusal-secret-999"
		proposedSentinel = "proposed-username-secret-888"
	)
	mod := &auditedConnector{name: "sso"}
	e := testenv.NewOnDiskConfigured(t, func(cfg *app.Config) {
		cfg.Extensions = app.Extensions{Modules: []app.Module{mod}}
		cfg.TrustedProxies = "127.0.0.1"
		cfg.AuthExternalProvision = serverconfig.ProvisionAuto
	})
	st := e.Store()
	cap10 := func() *store.TenantLimit { return &store.TenantLimit{Max: 10} }
	if _, err := st.CreateTenant(t.Context(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), store.NewTenant{Slug: "second", Name: "Second"}, cap10); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTenant(t.Context(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), store.NewTenant{Slug: "closed", Name: "Closed"}, cap10); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DisableTenant(t.Context(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), 3, store.LockReasonAdmin); err != nil {
		t.Fatal(err)
	}

	// Prepare linked accounts: disabled in tenant 2, locked in tenant 2, active in disabled tenant 3.
	disUser, _, err := st.InTenant(2).CreateExternalUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "disuser", "acme", subSentinel+":dis")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InTenant(2).DisableUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), disUser.ID); err != nil {
		t.Fatal(err)
	}
	lckUser, _, err := st.InTenant(2).CreateExternalUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "lckuser", "acme", subSentinel+":lck")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InTenant(2).LockUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), lckUser.ID, store.LockReasonPolicy, nil); err != nil {
		t.Fatal(err)
	}
	// Enable tenant 3 briefly to link a user, then disable it again.
	if _, err := st.EnableTenant(t.Context(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), 3); err != nil {
		t.Fatal(err)
	}
	t3User, _, err := st.InTenant(3).CreateExternalUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "t3user", "acme", subSentinel+":t3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DisableTenant(t.Context(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), 3, store.LockReasonAdmin); err != nil {
		t.Fatal(err)
	}
	// Existing username in tenant 2 for IDENTITY_USERNAME_TAKEN.
	if _, _, err := st.InTenant(2).CreateExternalUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "takenname", "acme", subSentinel+":owner"); err != nil {
		t.Fatal(err)
	}

	// Clear setup events before running refusal scenarios.
	if err := st.DB().Exec("DELETE FROM audit_events").Error; err != nil {
		t.Fatal(err)
	}

	handle := strings.Repeat("a", 64)
	postCallback := func(query, reqID, xff string) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, e.URL()+"/api/v1/x/sso/callback?"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Request-ID", reqID)
		req.Header.Set("X-Forwarded-For", xff)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body struct {
			Refusal string `json:"refusal"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return body.Refusal
	}

	// 1. Linked account disabled (public POST route, trusted proxy) -> module, user, tenant 2, no route-level ok!
	if got := postCallback("outcome_only=1&in=2&subject="+url.QueryEscape(subSentinel+":dis")+"&username=disuser&handle="+handle, "r-dis", "198.51.100.21"); got != messages.ErrorUserDisabled {
		t.Fatalf("disabled = %q", got)
	}
	// 2. Linked account locked -> module, user, tenant 2.
	if got := postCallback("outcome_only=1&in=2&subject="+url.QueryEscape(subSentinel+":lck")+"&username=lckuser&handle="+handle, "r-lck", "198.51.100.22"); got != messages.ErrorAccountLocked {
		t.Fatalf("locked = %q", got)
	}
	// 3. TENANT_DISABLED, no account yet -> module, identity_source, tenant 3.
	if got := postCallback("outcome_only=1&in=3&subject="+url.QueryEscape(subSentinel+":newt3")+"&username="+proposedSentinel+"&handle="+handle, "r-tdis", "198.51.100.23"); got != messages.ErrorTenantDisabled {
		t.Fatalf("unlinked tenant disabled = %q", got)
	}
	// 4. IDENTITY_NOT_PROVISIONED in tenant 2 -> module, identity_source, tenant 2.
	if got := postCallback("outcome_only=1&in=2&linked_only=1&subject="+url.QueryEscape(subSentinel+":unlinked2")+"&username="+proposedSentinel+"&handle="+handle, "r-np2", "198.51.100.24"); got != messages.ErrorIdentityNotProvisioned {
		t.Fatalf("not provisioned tenant 2 = %q", got)
	}
	// 5. IDENTITY_NOT_PROVISIONED in unknown tenant 999 -> module, identity_source, default tenant 1.
	if got := postCallback("outcome_only=1&in=999&linked_only=1&subject="+url.QueryEscape(subSentinel+":unlinked999")+"&username="+proposedSentinel+"&handle="+handle, "r-np999", "198.51.100.25"); got != messages.ErrorIdentityNotProvisioned {
		t.Fatalf("not provisioned unknown tenant = %q", got)
	}
	// 6. IDENTITY_USERNAME_TAKEN in tenant 2 -> module, identity_source, tenant 2.
	if got := postCallback("outcome_only=1&in=2&subject="+url.QueryEscape(subSentinel+":taken")+"&username=takenname&handle="+handle, "r-taken", "198.51.100.26"); got != messages.ErrorIdentityUsernameTaken {
		t.Fatalf("username taken = %q", got)
	}
	// 7. TENANT_NOT_FOUND -> Outcome shows SERVICE_UNAVAILABLE to the browser,
	// while the audit event records TENANT_NOT_FOUND on identity_source in default tenant 1.
	if got := postCallback("outcome_only=1&in=999&subject="+url.QueryEscape(subSentinel+":notenant")+"&username="+proposedSentinel+"&handle="+handle, "r-tnf", "198.51.100.27"); got != messages.ErrorServiceUnavailable {
		t.Fatalf("tenant not found outcome = %q, want SERVICE_UNAVAILABLE", got)
	}

	// 8. Linked account in disabled tenant 3 completes at GET /api/v1/auth/complete -> session, user, tenant 3.
	b := browser(t)
	b.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		req.Header.Set("X-Forwarded-For", "198.51.100.28")
		if strings.HasSuffix(req.URL.Path, "/x/sso/start") {
			q := req.URL.Query()
			q.Set("in", "3")
			q.Set("subject", subSentinel+":t3")
			q.Set("username", "t3user")
			req.URL.RawQuery = q.Encode()
		}
		if req.URL.Path == "/" || req.URL.Path == "/login" {
			return http.ErrUseLastResponse
		}
		return nil
	}
	req, _ := http.NewRequest(http.MethodGet, e.URL()+"/api/v1/auth/sign-in/start?source=acme", nil)
	req.Header.Set("X-Forwarded-For", "198.51.100.28")
	resp, err := b.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if code, _ := refusalOf(t, e, b); code != messages.ErrorTenantDisabled {
		t.Fatalf("linked tenant disabled sign-in refusal = %q", code)
	}

	// 9. Things that must leave NO event: RefuseSignIn (IDENTITY_SIGN_IN_FAILED),
	// invalid handle, invalid ticket.
	b2 := browser(t)
	b2.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if strings.HasSuffix(req.URL.Path, "/x/sso/start") {
			q := req.URL.Query()
			q.Set("refuse", "1")
			req.URL.RawQuery = q.Encode()
		}
		if req.URL.Path == "/" || req.URL.Path == "/login" {
			return http.ErrUseLastResponse
		}
		return nil
	}
	if _, _, _ = get(t, b2, e.URL()+"/api/v1/auth/sign-in/start?source=acme"); true {
		if code, _ := refusalOf(t, e, b2); code != messages.ErrorIdentitySignInFailed {
			t.Fatalf("RefuseSignIn refusal = %q", code)
		}
	}
	// Invalid handle on a public callback (FinishSignIn redirects to /login): no event.
	reqBad, _ := http.NewRequest(http.MethodPost, e.URL()+"/api/v1/x/sso/callback?subject="+url.QueryEscape(subSentinel+":badhandle")+"&username=u&handle=not-a-handle", nil)
	reqBad.Header.Set("X-Request-ID", "r-badh")
	reqBad.Header.Set("X-Forwarded-For", "198.51.100.29")
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if respBad, err := noFollow.Do(reqBad); err != nil {
		t.Fatal(err)
	} else {
		_ = respBad.Body.Close()
		if respBad.StatusCode != http.StatusFound {
			t.Fatalf("bad handle callback = %d, want 302", respBad.StatusCode)
		}
	}
	_, _, _ = get(t, browser(t), e.URL()+"/api/v1/auth/complete?ticket=bogus")

	// Wait for the refusal flusher (1s interval) to persist all 8 refusal events.
	type wantRow struct {
		tenant     uint
		actorKind  string
		actorName  string
		objectKind string
		objectID   string
		code       string
		clientAddr string
		peerAddr   string
	}
	want := []wantRow{
		{2, auditlog.ActorExtension, "sso", "user", strconv.FormatUint(uint64(disUser.ID), 10), messages.ErrorUserDisabled, "198.51.100.21", "127.0.0.1"},
		{2, auditlog.ActorExtension, "sso", "user", strconv.FormatUint(uint64(lckUser.ID), 10), messages.ErrorAccountLocked, "198.51.100.22", "127.0.0.1"},
		{3, auditlog.ActorExtension, "sso", "identity_source", "acme", messages.ErrorTenantDisabled, "198.51.100.23", "127.0.0.1"},
		{2, auditlog.ActorExtension, "sso", "identity_source", "acme", messages.ErrorIdentityNotProvisioned, "198.51.100.24", "127.0.0.1"},
		{1, auditlog.ActorExtension, "sso", "identity_source", "acme", messages.ErrorIdentityNotProvisioned, "198.51.100.25", "127.0.0.1"},
		{2, auditlog.ActorExtension, "sso", "identity_source", "acme", messages.ErrorIdentityUsernameTaken, "198.51.100.26", "127.0.0.1"},
		{1, auditlog.ActorExtension, "sso", "identity_source", "acme", messages.ErrorTenantNotFound, "198.51.100.27", "127.0.0.1"},
		{3, auditlog.ActorSession, "t3user", "user", strconv.FormatUint(uint64(t3User.ID), 10), messages.ErrorTenantDisabled, "198.51.100.28", "127.0.0.1"},
	}

	var got []auditlog.Event
	e.EventuallyNoFail(10*time.Second, func() bool {
		got = allAuditEvents(t, st)
		return len(got) >= len(want)
	})
	// Ensure no extra events (such as route-level ok on callback or IDENTITY_SIGN_IN_FAILED).
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d:\n%+v", len(got), len(want), got)
	}
	for i, w := range want {
		ev := got[i]
		if ev.TenantID != w.tenant || ev.ActorKind != w.actorKind || ev.ActorName != w.actorName ||
			ev.Action != auth.AuditSignIn || ev.ObjectKind != w.objectKind || ev.ObjectID != w.objectID ||
			ev.Result != auditlog.ResultRefused || ev.Code != w.code ||
			ev.ClientAddr != w.clientAddr || ev.PeerAddr != w.peerAddr {
			t.Errorf("event %d:\n  got  %+v\n  want %+v", i, ev, w)
		}
	}
	// Neither subject nor proposed username may appear in any column.
	assertNoSentinelInEvents(t, got, subSentinel, proposedSentinel, "takenname")
}
