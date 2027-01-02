package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/mfa"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestStepUpPasswordPolicyAndCategories(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	node := &store.Node{UUID: "node-su-1", Name: "gpu-su", RuntimeDriver: "docker"}
	if err := st.DB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewTokenSigner("step-up-test-signing-key", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	mgr := webterm.New(st.WebTermRepo())
	router := routerAt(Deps{
		Store:      st,
		AuthSigner: signer,
		NodeCaps: func(string) []string {
			return []string{proto.CapWebterm, proto.CapWebtermPolicy, proto.CapWebtermHost, proto.CapWebtermContainer}
		},
		Terminal: TerminalHooks{
			Sessions: mgr,
			Open: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
				a, b := net.Pipe()
				_ = b.Close()
				return a, nil
			},
		},
	}, clock)

	// Sign in to obtain a real interactive session cookie.
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"`+testPassword+`"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", loginRec.Code, loginRec.Body.String())
	}
	cookies := loginRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie")
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Tightening high_risk_action_verification_mode from off -> password requires no step-up.
	if rec := do(http.MethodPatch, "/api/v1/security/settings", `{"high_risk_action_verification_mode":"password"}`); rec.Code != http.StatusOK {
		t.Fatalf("enable high_risk_action_verification_mode=password: %d %s", rec.Code, rec.Body.String())
	}

	// 1. Loosening security switch requires step-up.
	rec := do(http.MethodPatch, "/api/v1/security/settings", `{"inference_open_access":true}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("loosen inference_open_access = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body.String())
	}
	// Tightening (or no-op false) requires NO step-up.
	if rec := do(http.MethodPatch, "/api/v1/security/settings", `{"inference_open_access":false}`); rec.Code != http.StatusOK {
		t.Fatalf("tighten inference_open_access = %d %s, want 200", rec.Code, rec.Body.String())
	}

	// 2. Disabling Web Terminal requires NO step-up; re-enabling DOES require step-up.
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":false}`); rec.Code != http.StatusOK {
		t.Fatalf("disable terminal = %d %s, want 200", rec.Code, rec.Body.String())
	}
	rec = do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("re-enable terminal = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body.String())
	}

	// 3. Read platform token needs NO step-up; write platform token DOES.
	if rec := do(http.MethodPost, "/api/v1/platform-tokens", `{"name":"ci-read","scope":"read"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create read token = %d %s, want 201", rec.Code, rec.Body.String())
	}
	rec = do(http.MethodPost, "/api/v1/platform-tokens", `{"name":"ci-write","scope":"write"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("create write token = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body.String())
	}

	// 4. SSH key rotate requires step-up.
	rec = do(http.MethodPost, "/api/v1/ssh-key/rotate", `{}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("rotate ssh key = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body.String())
	}

	// 5. Host terminal requires step-up; preflight announces host_step_up_required.
	_ = st.SetSetting(store.SettingTerminalPolicy, `{"enabled":true}`)
	rec = do(http.MethodGet, "/api/v1/nodes/"+node.UUID+"/terminal/settings", "")
	var pf map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &pf); err != nil {
		t.Fatal(err)
	}
	if pf["host_step_up_required"] != true {
		t.Fatalf("preflight = %+v, want host_step_up_required=true", pf)
	}
	rec = do(http.MethodGet, "/api/v1/nodes/"+node.UUID+"/terminal?target=host", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("host terminal = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body.String())
	}

	// 6. Wrong password fails step-up.
	rec = do(http.MethodPost, "/api/v1/auth/step-up", `{"password":"wrong-password"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), ErrorCurrentPasswordInvalid) {
		t.Fatalf("wrong step-up password = %d %s", rec.Code, rec.Body.String())
	}

	// 7. Correct password grants 5-minute step-up window; all gated actions now pass.
	rec = do(http.MethodPost, "/api/v1/auth/step-up", `{"password":"`+testPassword+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ttl_seconds":300`) {
		t.Fatalf("step-up verify = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPatch, "/api/v1/security/settings", `{"inference_open_access":true}`); rec.Code != http.StatusOK {
		t.Fatalf("loosen after step-up = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/v1/platform-tokens", `{"name":"ci-write","scope":"write"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create write token after step-up = %d %s, want 201", rec.Code, rec.Body.String())
	}

	// 8. After 5 minutes expire, loosening high_risk_action_verification_mode back to off is blocked again.
	now = now.Add(6 * time.Minute)
	rec = do(http.MethodPatch, "/api/v1/security/settings", `{"high_risk_action_verification_mode":"off"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("loosen high_risk_action_verification_mode after expiry = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body.String())
	}
}

func TestStepUpGuardsAllHighRiskEndpoints(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	member, err := st.InTenant(store.DefaultTenantID).CreateLocalUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "alice", "Alice", testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSecurityPolicy(store.SecurityPolicy{HighRiskActionVerificationMode: store.HighRiskVerificationPassword}); err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewTokenSigner("step-up-all-routes-key", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	outbound := &editableOutboundSettings{
		value: dto.ServerOutboundPolicy{RestrictPrivateHosts: true, AllowPrivateHosts: []string{"10.0.0.1"}, Editable: true, Revision: "v1"},
	}
	plugins := &fakePlugins{}
	router := routerAt(Deps{
		Store:      st,
		AuthSigner: signer,
		Server:     outbound,
		Extensions: ExtensionDeps{Plugins: plugins},
	}, clock)

	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"`+testPassword+`"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", loginRec.Code, loginRec.Body.String())
	}
	cookies := loginRec.Result().Cookies()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	requireBlocked := func(name, method, path, body string) {
		t.Helper()
		rec := do(method, path, body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
			t.Fatalf("%s = %d %s, want 403 STEP_UP_REQUIRED", name, rec.Code, rec.Body.String())
		}
	}

	// MCP dedicated route: enabling is blocked; disabling is allowed without step-up.
	requireBlocked("PUT /api/v1/mcp/settings enable", http.MethodPut, "/api/v1/mcp/settings", `{"enabled":true}`)
	if rec := do(http.MethodPut, "/api/v1/mcp/settings", `{"enabled":false}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/mcp/settings disable = %d %s, want 200", rec.Code, rec.Body.String())
	}

	// Outbound policy: loosening (restrict=false or adding private host) blocked; keeping/tightening allowed.
	requireBlocked("outbound-policy disable restrict", http.MethodPut, "/api/v1/server/outbound-policy", `{"restrict_private_hosts":false,"allow_private_hosts":["10.0.0.1"],"revision":"v1"}`)
	requireBlocked("outbound-policy add host", http.MethodPut, "/api/v1/server/outbound-policy", `{"restrict_private_hosts":true,"allow_private_hosts":["10.0.0.1","10.0.0.2"],"revision":"v1"}`)
	if rec := do(http.MethodPut, "/api/v1/server/outbound-policy", `{"restrict_private_hosts":true,"allow_private_hosts":[],"revision":"v1"}`); rec.Code != http.StatusOK {
		t.Fatalf("outbound-policy tighten = %d %s, want 200", rec.Code, rec.Body.String())
	}

	// auth_policy: tightening allowed, loosening blocked.
	if rec := do(http.MethodPut, "/api/v1/settings/auth_policy", `{"local_password":"local_admin","external_provision":"existing"}`); rec.Code != http.StatusOK {
		t.Fatalf("auth_policy tighten = %d %s, want 200", rec.Code, rec.Body.String())
	}
	requireBlocked("auth_policy loosen local_password", http.MethodPut, "/api/v1/settings/auth_policy", `{"local_password":"all","external_provision":"existing"}`)
	requireBlocked("auth_policy loosen external_provision", http.MethodPut, "/api/v1/settings/auth_policy", `{"local_password":"local_admin","external_provision":"auto"}`)

	// session_policy: shortening allowed, lengthening blocked.
	if rec := do(http.MethodPut, "/api/v1/settings/session_policy", `{"idle_timeout":"30m","max_lifetime":"4h"}`); rec.Code != http.StatusOK {
		t.Fatalf("session_policy tighten = %d %s, want 200", rec.Code, rec.Body.String())
	}
	requireBlocked("session_policy lengthen idle_timeout", http.MethodPut, "/api/v1/settings/session_policy", `{"idle_timeout":"2h","max_lifetime":"4h"}`)
	requireBlocked("session_policy lengthen max_lifetime", http.MethodPut, "/api/v1/settings/session_policy", `{"idle_timeout":"30m","max_lifetime":"24h"}`)

	// SSH key import blocked.
	requireBlocked("PUT /api/v1/ssh-key import", http.MethodPut, "/api/v1/ssh-key", `{"private_key":"-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----"}`)

	// Plugins: install, upgrade, enable, rollback, overrides blocked; disable allowed without step-up.
	requireBlocked("plugin install", http.MethodPost, "/api/v1/plugins/install", "tarball")
	requireBlocked("plugin upgrade", http.MethodPost, "/api/v1/plugins/acme_backup/upgrade", "tarball")
	requireBlocked("plugin enable", http.MethodPost, "/api/v1/plugins/acme_backup/enable", "")
	requireBlocked("plugin rollback", http.MethodPost, "/api/v1/plugins/acme_backup/rollback", "")
	requireBlocked("plugin override", http.MethodPost, "/api/v1/plugins/overrides", `{"owner":"acme_backup","kind":"node_holds","entry":"node-1","action":"delete","reason":"emergency override test"}`)
	if rec := do(http.MethodPost, "/api/v1/plugins/acme_backup/disable", ""); rec.Code != http.StatusOK {
		t.Fatalf("plugin disable without step-up = %d %s, want 200", rec.Code, rec.Body.String())
	}

	// Account elevation & credential routes blocked; revoking admin / creating regular member allowed.
	memberID := fmt.Sprintf("%d", member.ID)
	requireBlocked("grant-admin", http.MethodPost, "/api/v1/users/"+memberID+"/grant-admin", "")
	requireBlocked("reset password", http.MethodPost, "/api/v1/users/"+memberID+"/password", `{"password":"new-password-123"}`)
	requireBlocked("reset mfa", http.MethodPost, "/api/v1/users/"+memberID+"/mfa/reset", "")
	requireBlocked("link external identity", http.MethodPost, "/api/v1/users/"+memberID+"/identities", `{"source":"oidc","subject":"attacker-sub"}`)

	// Complete step-up and verify MCP enable + identity link + plugin enable succeed.
	if rec := do(http.MethodPost, "/api/v1/auth/step-up", `{"password":"`+testPassword+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("step-up verify = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPut, "/api/v1/mcp/settings", `{"enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/mcp/settings after step-up = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/v1/users/"+memberID+"/identities", `{"source":"oidc","subject":"corp-sub-1"}`); rec.Code != http.StatusCreated {
		t.Fatalf("link identity after step-up = %d %s, want 201", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/v1/plugins/acme_backup/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("plugin enable after step-up = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestStepUpOffEmptyBodyRefusedAndNotAudited(t *testing.T) {
	st, auditMem := auditedStore(t)
	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, fixtureAction), "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewTokenSigner("step-up-off-empty-key", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{Store: st, AuthSigner: signer})
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"`+testPassword+`"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	cookies := loginRec.Result().Cookies()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/step-up", strings.NewReader(`{}`))
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), ErrorFieldInvalid) {
		t.Fatalf("empty step-up when off = %d %s, want 400 FIELD_INVALID", rec.Code, rec.Body.String())
	}
	for _, ev := range auditMem.Events() {
		if ev.Action == auth.AuditStepUp && ev.Result == store.AuditResultOK {
			t.Fatalf("unexpected ok audit event for empty step-up when off: %+v", ev)
		}
	}
}

func TestStepUpWritePlatformTokenEnforcement(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	admin, err := st.InTenant(store.DefaultTenantID).AuthenticateUser("admin", testPassword)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewTokenSigner("step-up-token-key", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rawToken, _, err := st.InTenant(store.DefaultTenantID).CreatePlatformToken(
		store.SystemAudit(store.AuditSourceSeed, "tests.prepare"),
		admin.ID, "ci-write", store.PlatformTokenWrite, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{Store: st, AuthSigner: signer})
	doToken := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+rawToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Self-lockout check must run even for write platform API tokens (SessionID == ""):
	// admin has no TOTP enrolled, so switching to totp must be refused.
	rec := doToken(http.MethodPatch, "/api/v1/security/settings", `{"high_risk_action_verification_mode":"totp"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpMFANotEnrolled) {
		t.Fatalf("write token enabling totp without enrollment = %d %s, want 403 STEP_UP_MFA_NOT_ENROLLED", rec.Code, rec.Body.String())
	}

	// Admin DOES have a local password, so enabling password mode succeeds; once enabled,
	// write tokens cannot invoke guarded loosening routes.
	if rec := doToken(http.MethodPatch, "/api/v1/security/settings", `{"high_risk_action_verification_mode":"password"}`); rec.Code != http.StatusOK {
		t.Fatalf("write token enabling password mode = %d %s, want 200", rec.Code, rec.Body.String())
	}
	rec = doToken(http.MethodPatch, "/api/v1/security/settings", `{"inference_open_access":true}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("write token loosening security setting = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body.String())
	}
	rec = doToken(http.MethodPut, "/api/v1/mcp/settings", `{"enabled":true}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("write token enabling MCP = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body.String())
	}
}

func TestStepUpTrackerIndependentFactorTTLsAndRace(t *testing.T) {
	var tracker stepUpTracker
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// Verify password at t=0 (valid until t=5m).
	tracker.mark("sess-1", true, false, t0.Add(5*time.Minute), t0)
	// Verify TOTP at t=3m (valid until t=8m) — must NOT extend password beyond t=5m.
	t3 := t0.Add(3 * time.Minute)
	tracker.mark("sess-1", false, true, t3.Add(5*time.Minute), t3)

	if !tracker.satisfies("sess-1", true, true, t0.Add(4*time.Minute)) {
		t.Fatal("expected both password and totp valid at t=4m")
	}
	// At t=6m: password MUST be expired, totp still valid.
	t6 := t0.Add(6 * time.Minute)
	if tracker.satisfies("sess-1", true, false, t6) {
		t.Fatal("password TTL was wrongly stretched past 5m by a later TOTP verification")
	}
	if !tracker.satisfies("sess-1", false, true, t6) {
		t.Fatal("expected totp still valid at t=6m")
	}
	if tracker.satisfies("sess-1", true, true, t6) {
		t.Fatal("expected password+totp unsatisfied once password expired at t=6m")
	}

	// Concurrent safety under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sid := fmt.Sprintf("sess-race-%d", idx%3)
			for j := 0; j < 100; j++ {
				now := t0.Add(time.Duration(j) * time.Second)
				tracker.mark(sid, j%2 == 0, j%3 == 0, now.Add(stepUpTTL), now)
				_ = tracker.satisfies(sid, true, true, now)
			}
		}(i)
	}
	wg.Wait()
}

func TestStepUpLoginThrottling(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSecurityPolicy(store.SecurityPolicy{HighRiskActionVerificationMode: store.HighRiskVerificationPassword}); err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewTokenSigner("step-up-throttle-key", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	router := routerAt(Deps{Store: st, AuthSigner: signer}, clock)
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"`+testPassword+`"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	cookies := loginRec.Result().Cookies()

	var throttled bool
	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/step-up", strings.NewReader(`{"password":"wrong-password"}`))
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			throttled = true
			break
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d = %d %s, want 400 or 429", i, rec.Code, rec.Body.String())
		}
	}
	if !throttled {
		t.Fatal("expected repeated wrong step-up passwords to trigger 429 throttle")
	}
}

func TestStepUpTOTPPreventsSelfLockoutAndVerifiesCode(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	adminUser, err := st.InTenant(store.DefaultTenantID).AuthenticateUser("admin", testPassword)
	if err != nil {
		t.Fatal(err)
	}
	box, err := auth.NewSecretbox("step-up-totp-master-secret")
	if err != nil {
		t.Fatal(err)
	}
	st.SetSecretbox(box)
	signer, err := auth.NewTokenSigner("step-up-totp-test-signing-key", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	router := routerAt(Deps{Store: st, AuthSigner: signer}, clock)

	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"`+testPassword+`"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", loginRec.Code, loginRec.Body.String())
	}
	cookies := loginRec.Result().Cookies()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Enabling totp step-up before enrolling TOTP is refused so the admin cannot lock themselves out.
	rec := do(http.MethodPatch, "/api/v1/security/settings", `{"high_risk_action_verification_mode":"password_and_totp"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpMFANotEnrolled) {
		t.Fatalf("enable totp without enrollment = %d %s, want 403 STEP_UP_MFA_NOT_ENROLLED", rec.Code, rec.Body.String())
	}

	// Enroll TOTP on admin account.
	tenant := st.InTenant(store.DefaultTenantID)
	e, err := tenant.BeginTOTPEnrollment(adminUser.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	initCode, err := mfa.TOTPCode(e.Secret, mfa.TOTPStep(now))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tenant.EnableTOTP(store.SystemAudit(store.AuditSourceSeed, "test"), adminUser.ID, e.Token, initCode, now); err != nil {
		t.Fatal(err)
	}

	// Now enabling password_and_totp succeeds.
	if rec := do(http.MethodPatch, "/api/v1/security/settings", `{"high_risk_action_verification_mode":"password_and_totp"}`); rec.Code != http.StatusOK {
		t.Fatalf("enable password_and_totp = %d %s", rec.Code, rec.Body.String())
	}

	// Advance one TOTP step so code is fresh.
	now = now.Add(35 * time.Second)
	freshCode, err := mfa.TOTPCode(e.Secret, mfa.TOTPStep(now))
	if err != nil {
		t.Fatal(err)
	}

	// Wrong TOTP fails with 400 MFA_CODE_INVALID (consistent with other authenticated MFA routes).
	rec = do(http.MethodPost, "/api/v1/auth/step-up", `{"password":"`+testPassword+`","totp_code":"000000"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), ErrorMFACodeInvalid) {
		t.Fatalf("wrong totp = %d %s, want 400 MFA_CODE_INVALID", rec.Code, rec.Body.String())
	}

	// Right password + TOTP succeeds and unlocks high-risk action.
	rec = do(http.MethodPost, "/api/v1/auth/step-up", `{"password":"`+testPassword+`","totp_code":"`+freshCode+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("step-up password+totp = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPatch, "/api/v1/security/settings", `{"playground_preview_network":true}`); rec.Code != http.StatusOK {
		t.Fatalf("loosen after password+totp step-up = %d %s", rec.Code, rec.Body.String())
	}
}

func TestStepUpPasswordModePreventsPasswordlessAdminSelfLockoutAndPreflight(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, err := auth.NewTokenSigner("step-up-sso-admin-key", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	node := &store.Node{UUID: "node-sso-1", Name: "gpu-sso", RuntimeDriver: "docker"}
	if err := st.DB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	ssoAdmin := store.User{TenantID: store.DefaultTenantID, Username: "sso-admin", Role: auth.RoleAdmin, PasswordHash: ""}
	if err := st.DB().Create(&ssoAdmin).Error; err != nil {
		t.Fatal(err)
	}
	sessToken, err := managementSessionTestToken(t, st, signer, auth.Claims{UserID: ssoAdmin.ID, Username: ssoAdmin.Username, Role: auth.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{
		Store:      st,
		AuthSigner: signer,
		NodeCaps: func(string) []string {
			return []string{proto.CapWebterm, proto.CapWebtermPolicy, proto.CapWebtermHost, proto.CapWebtermContainer}
		},
	})
	for _, mode := range []string{"password", "password_and_totp"} {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/security/settings", strings.NewReader(`{"high_risk_action_verification_mode":"`+mode+`"}`))
		req.Header.Set("Authorization", "Bearer "+sessToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpPasswordNotSet) {
			t.Fatalf("passwordless admin enabling %s = %d %s, want 403 STEP_UP_PASSWORD_NOT_SET", mode, rec.Code, rec.Body.String())
		}
	}

	// When high_risk_action_verification_mode=password is active, host terminal preflight reports step_up_password_set=false
	// so the SSO-only admin sees STEP_UP_PASSWORD_NOT_SET up front instead of a broken password prompt.
	if err := st.SetSecurityPolicy(store.SecurityPolicy{HighRiskActionVerificationMode: store.HighRiskVerificationPassword}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+node.UUID+"/terminal/settings", nil)
	req.Header.Set("Authorization", "Bearer "+sessToken)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preflight = %d %s", rec.Code, rec.Body.String())
	}
	var pf map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &pf); err != nil {
		t.Fatal(err)
	}
	if pf["host_step_up_required"] != true || pf["step_up_password_set"] != false {
		t.Fatalf("preflight = %+v, want host_step_up_required=true and step_up_password_set=false", pf)
	}
}

func TestStepUpNonDefaultTenantAdmin(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	if err := st.SetSecurityPolicy(store.SecurityPolicy{HighRiskActionVerificationMode: store.HighRiskVerificationPassword}); err != nil {
		t.Fatal(err)
	}
	tenantObj, err := st.CreateTenant(context.Background(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), store.NewTenant{Slug: "team-b", Name: "Team B"}, func() *store.TenantLimit { return nil })
	if err != nil {
		t.Fatal(err)
	}
	teamAdmin, err := st.InTenant(tenantObj.Tenant.ID).CreateLocalUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "boss", "Boss", testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InTenant(tenantObj.Tenant.ID).GrantAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), teamAdmin.ID); err != nil {
		t.Fatal(err)
	}
	teamMember, err := st.InTenant(tenantObj.Tenant.ID).CreateLocalUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "worker", "Worker", testPassword)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewTokenSigner("step-up-tenant-b-key", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, err := managementSessionTestToken(t, st, signer, auth.Claims{
		UserID:   teamAdmin.ID,
		TenantID: uint(tenantObj.Tenant.ID),
		Username: teamAdmin.Username,
		Role:     auth.RoleAdmin,
	})
	if err != nil {
		t.Fatal(err)
	}
	router := routerAt(Deps{Store: st, AuthSigner: signer}, clock)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Non-default tenant admin granting admin is gated by step-up.
	memberID := fmt.Sprintf("%d", teamMember.ID)
	rec := do(http.MethodPost, "/api/v1/users/"+memberID+"/grant-admin", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("tenant admin grant-admin before step-up = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body.String())
	}
	// Verifying step-up in their own tenant unlocks grant-admin.
	if rec := do(http.MethodPost, "/api/v1/auth/step-up", `{"password":"`+testPassword+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("tenant admin step-up = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/v1/users/"+memberID+"/grant-admin", ""); rec.Code != http.StatusOK {
		t.Fatalf("tenant admin grant-admin after step-up = %d %s, want 200", rec.Code, rec.Body.String())
	}
}
