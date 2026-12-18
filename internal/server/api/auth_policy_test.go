package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

type liveAuthSessionServer struct {
	StaticServerSettings
	mu                sync.Mutex
	localPassword     string
	externalProvision string
	idleTimeout       time.Duration
	maxLifetime       time.Duration
}

func (s *liveAuthSessionServer) AuthLocalPassword() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.localPassword
}

func (s *liveAuthSessionServer) SessionDurations() (time.Duration, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idleTimeout, s.maxLifetime
}

func (s *liveAuthSessionServer) SetAuthPolicy(_ context.Context, lp, ep string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.localPassword, s.externalProvision = lp, ep
	return nil
}

func (s *liveAuthSessionServer) SetSessionPolicy(_ context.Context, idle, maxLife time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idleTimeout, s.maxLifetime = idle, maxLife
	return nil
}

// Live auth_policy and session_policy settings take effect across sign-in
// options, password login, user creation, session creation and session renewal
// without rebuilding the router (GWKS-1017).
func TestLiveAuthAndSessionPolicySettingsAreEnforcedWithoutRestart(t *testing.T) {
	signer, err := auth.NewTokenSigner("live-auth-policy-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	st := managementSessionTestStore(t)
	if _, _, _, err := st.EnsureAdmin("admin", "gpuworks-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InTenant(store.DefaultTenantID).CreateLocalUser("member", "Member", "gpuworks-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	live := &liveAuthSessionServer{
		localPassword:     auth.LocalPasswordAll,
		externalProvision: auth.ExternalProvisionAuto,
		idleTimeout:       2 * time.Hour,
		maxLifetime:       24 * time.Hour,
	}
	router := Router(Deps{Store: st, Bus: st.Bus, AuthSigner: signer, Server: live})
	adminToken, _ := managementSessionTestToken(t, st, signer, auth.Claims{UserID: 1, Username: "admin", Role: "admin"})

	// Initially member can sign in with a local password and gets the 2h/24h window.
	loginReq := func(user string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"username":"`+user+`","password":"gpuworks-test-password-2026"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := loginReq("member"); rec.Code != http.StatusOK {
		t.Fatalf("member login under all = %d %s", rec.Code, rec.Body)
	}

	// Switch to local_admin and shorter session deadlines through PUT /settings.
	if rec := serverSettingsCall(router, http.MethodPut, "/api/v1/settings/auth_policy", adminToken,
		`{"local_password":"local_admin","external_provision":"existing"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT auth_policy = %d %s", rec.Code, rec.Body)
	}
	if rec := serverSettingsCall(router, http.MethodPut, "/api/v1/settings/session_policy", adminToken,
		`{"idle_timeout":"15m","max_lifetime":"4h"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT session_policy = %d %s", rec.Code, rec.Body)
	}

	// Non-local-admin login is now refused and sign-in-options reports local_admin.
	if rec := loginReq("member"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ErrorLocalPasswordDisabled) {
		t.Fatalf("member login under local_admin = %d %s", rec.Code, rec.Body)
	}
	optsRec := httptest.NewRecorder()
	router.ServeHTTP(optsRec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/sign-in-options", nil))
	var opts struct {
		LocalPassword string `json:"local_password"`
	}
	if err := json.Unmarshal(optsRec.Body.Bytes(), &opts); optsRec.Code != http.StatusOK || err != nil || opts.LocalPassword != auth.LocalPasswordLocalAdmin {
		t.Fatalf("sign-in-options = %d %s", optsRec.Code, optsRec.Body)
	}

	// Creating a local user with a password is also refused under local_admin.
	if rec := serverSettingsCall(router, http.MethodPost, "/api/v1/users", adminToken,
		`{"username":"bob","password":"gpuworks-test-password-2026"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ErrorLocalPasswordDisabled) {
		t.Fatalf("POST /users with password under local_admin = %d %s", rec.Code, rec.Body)
	}

	// A new local-admin login uses the updated 15m/4h session durations.
	before := time.Now().UTC()
	rec := loginReq("admin")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin login = %d %s", rec.Code, rec.Body)
	}
	var loginResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &loginResp); err != nil {
		t.Fatal(err)
	}
	claims, err := signer.Verify(loginResp.Token)
	if err != nil {
		t.Fatal(err)
	}
	var sess store.ManagementSession
	if err := st.DB().Where("token_hash = ?", claims.SessionID).First(&sess).Error; err != nil {
		t.Fatal(err)
	}
	if got := sess.ExpiresAt.Sub(before); got < 14*time.Minute || got > 16*time.Minute {
		t.Fatalf("idle window = %v, want ~15m", got)
	}
	if got := sess.AbsoluteExpiresAt.Sub(before); got < 3*time.Hour+59*time.Minute || got > 4*time.Hour+time.Minute {
		t.Fatalf("max lifetime = %v, want ~4h", got)
	}
}
