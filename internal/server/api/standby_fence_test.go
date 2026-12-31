package api_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/featuregate"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/replicated"
	"gpuworks.ai/gpuworks/internal/server/standbyfence"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func newStandbyAPITestServer(t *testing.T, initialFenced bool) (http.Handler, *store.Store, string, *standbyfence.Controller) {
	t.Helper()
	st, err := store.OpenWith(memdb.DSN(t, ""), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if initialFenced {
		if err := st.SetStandbyFenceOffline(t.Context(), true, "blue-green shadow cluster", "cluster-install"); err != nil {
			t.Fatal(err)
		}
	}
	signer, err := auth.NewTokenSigner("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", "password123"); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	group := replicated.NewGroup(log)
	deps := api.Deps{
		Store:      st,
		AuthSigner: signer,
		AgentConnect: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		},
		InstallSh: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		},
		ProxyV1: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}),
	}
	ctrl, err := standbyfence.Wire(group, st, string(store.SettingStandbyFence), string(store.SettingWriteFreeze), log, &deps, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := api.Router(deps)
	loginRec := doAuthReq(h, http.MethodPost, "/api/v1/auth/login", "", `{"username":"admin","password":"password123"}`)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", loginRec.Code, loginRec.Body.String())
	}
	var loginBody struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginBody); err != nil || loginBody.Token == "" {
		t.Fatalf("login token = %s err=%v", loginRec.Body.String(), err)
	}
	return h, st, loginBody.Token, ctrl
}

func doAuthReq(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestStandbyFenceBlocksReadyzAgentWritesProxyAndShowsManifestBannerUntilActivated(t *testing.T) {
	h, _, token, _ := newStandbyAPITestServer(t, true)

	// /api/v1/readyz refuses with 503 CLUSTER_STANDBY_FENCED.
	readyz := doAuthReq(h, http.MethodGet, "/api/v1/readyz", "", "")
	if readyz.Code != http.StatusServiceUnavailable || readyz.Header().Get(proto.RefusalHeader) != proto.RefusalStandbyFenced || !strings.Contains(readyz.Body.String(), messages.ErrorClusterStandbyFenced) {
		t.Fatalf("fenced /api/v1/readyz = %d hdr=%q body=%s", readyz.Code, readyz.Header().Get(proto.RefusalHeader), readyz.Body.String())
	}

	// /api/v1/agent/connect refuses with 503 CLUSTER_STANDBY_FENCED before reaching hub.
	agentConn := doAuthReq(h, http.MethodGet, "/api/v1/agent/connect", "", "")
	if agentConn.Code != http.StatusServiceUnavailable || !strings.Contains(agentConn.Body.String(), messages.ErrorClusterStandbyFenced) {
		t.Fatalf("fenced /api/v1/agent/connect = %d body=%s", agentConn.Code, agentConn.Body.String())
	}

	// /v1/models inference proxy is refused while standby-fenced.
	v1 := doAuthReq(h, http.MethodGet, "/v1/models", "", "")
	if v1.Code != http.StatusForbidden || !strings.Contains(v1.Body.String(), messages.ErrorClusterStandbyFenced) {
		t.Fatalf("fenced /v1/models = %d body=%s", v1.Code, v1.Body.String())
	}

	// Control-plane reads work while standby-fenced.
	nodes := doAuthReq(h, http.MethodGet, "/api/v1/nodes", token, "")
	if nodes.Code != http.StatusOK {
		t.Fatalf("fenced GET /api/v1/nodes = %d body=%s", nodes.Code, nodes.Body.String())
	}

	// Console manifest exposes the standby banner via platform.message.code.
	manifestRec := doAuthReq(h, http.MethodGet, "/api/v1/console/manifest", token, "")
	if manifestRec.Code != http.StatusOK {
		t.Fatalf("fenced manifest = %d body=%s", manifestRec.Code, manifestRec.Body.String())
	}
	var manifest dto.ConsoleManifest
	if err := json.Unmarshal(manifestRec.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Platform == nil || manifest.Platform.Access != "locked" || manifest.Platform.Message.Code != messages.ErrorClusterStandbyFenced {
		t.Fatalf("unexpected standby manifest.Platform = %+v", manifest.Platform)
	}

	// Ordinary writes are refused while fenced.
	createNode := doAuthReq(h, http.MethodPost, "/api/v1/nodes", token, `{"name":"n1"}`)
	if createNode.Code != http.StatusForbidden || !strings.Contains(createNode.Body.String(), messages.ErrorClusterStandbyFenced) {
		t.Fatalf("fenced POST /api/v1/nodes = %d body=%s", createNode.Code, createNode.Body.String())
	}

	// Live activation lifts standby fencing with 0 restart.
	act := doAuthReq(h, http.MethodPost, "/api/v1/cluster/standby/activate", token, "")
	if act.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/cluster/standby/activate = %d body=%s", act.Code, act.Body.String())
	}
	var st dto.StandbyFenceStatus
	if err := json.Unmarshal(act.Body.Bytes(), &st); err != nil || st.Fenced {
		t.Fatalf("activate body = %s err=%v", act.Body.String(), err)
	}

	// Now readyz, agent connect, /v1 proxy, and manifest all open immediately.
	if rec := doAuthReq(h, http.MethodGet, "/api/v1/readyz", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("post-activate /api/v1/readyz = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doAuthReq(h, http.MethodGet, "/api/v1/agent/connect", "", ""); rec.Code != http.StatusTeapot {
		t.Fatalf("post-activate /api/v1/agent/connect = %d, want 418", rec.Code)
	}
	if rec := doAuthReq(h, http.MethodGet, "/v1/models", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("post-activate /v1/models = %d body=%s", rec.Code, rec.Body.String())
	}
	manifestAfter := doAuthReq(h, http.MethodGet, "/api/v1/console/manifest", token, "")
	var after dto.ConsoleManifest
	if err := json.Unmarshal(manifestAfter.Body.Bytes(), &after); err != nil || after.Platform != nil {
		t.Fatalf("post-activate manifest.Platform = %+v err=%v", after.Platform, err)
	}
}

func TestMaintenanceWriteFreezeBlocksWritesButKeepsInferenceAndAgentsLive(t *testing.T) {
	h, _, token, _ := newStandbyAPITestServer(t, false)

	// Freeze control-plane writes on Blue.
	rec := doAuthReq(h, http.MethodPut, "/api/v1/maintenance/write-freeze", token, `{"frozen":true,"reason":"blue-green cutover"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT write-freeze = %d body=%s", rec.Code, rec.Body.String())
	}

	// Inference proxy (/v1), agent connect, and /readyz stay 100% live!
	if r := doAuthReq(h, http.MethodGet, "/v1/models", "", ""); r.Code != http.StatusOK {
		t.Fatalf("frozen /v1/models = %d body=%s", r.Code, r.Body.String())
	}
	if r := doAuthReq(h, http.MethodGet, "/api/v1/agent/connect", "", ""); r.Code != http.StatusTeapot {
		t.Fatalf("frozen /api/v1/agent/connect = %d, want 418", r.Code)
	}
	if r := doAuthReq(h, http.MethodGet, "/api/v1/readyz", "", ""); r.Code != http.StatusOK {
		t.Fatalf("frozen /api/v1/readyz = %d body=%s", r.Code, r.Body.String())
	}

	// Writes are refused with MAINTENANCE_WRITE_FROZEN.
	if r := doAuthReq(h, http.MethodPost, "/api/v1/nodes", token, `{"name":"n1"}`); r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), messages.ErrorMaintenanceWriteFrozen) {
		t.Fatalf("frozen POST /api/v1/nodes = %d body=%s", r.Code, r.Body.String())
	}

	// Console manifest shows read_only MAINTENANCE_WRITE_FROZEN banner.
	mRec := doAuthReq(h, http.MethodGet, "/api/v1/console/manifest", token, "")
	var manifest dto.ConsoleManifest
	if err := json.Unmarshal(mRec.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Platform == nil || manifest.Platform.Access != "read_only" || manifest.Platform.Message.Code != messages.ErrorMaintenanceWriteFrozen {
		t.Fatalf("frozen manifest.Platform = %+v", manifest.Platform)
	}

	// Unfreeze works while frozen (platformRecoveryRoutes).
	if r := doAuthReq(h, http.MethodPut, "/api/v1/maintenance/write-freeze", token, `{"frozen":false}`); r.Code != http.StatusOK {
		t.Fatalf("unfreeze PUT write-freeze = %d body=%s", r.Code, r.Body.String())
	}
	if r := doAuthReq(h, http.MethodPost, "/api/v1/nodes", token, `{"name":"n1","server_url":"http://127.0.0.1:8800"}`); r.Code != http.StatusCreated {
		t.Fatalf("post-unfreeze POST /api/v1/nodes = %d body=%s", r.Code, r.Body.String())
	}
}

func TestStandbyFenceStrictBlockingRBACGenericSettingsAndIdempotency(t *testing.T) {
	h, st, adminToken, ctrl := newStandbyAPITestServer(t, true)
	var activatedCount int
	ctrl.SetOnActivate(func() { activatedCount++ })

	// Create a regular non-admin member user to verify RBAC.
	memberUser, err := st.InTenant(store.DefaultTenantID).CreateLocalUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "member1", "Member One", "password123")
	if err != nil {
		t.Fatalf("CreateLocalUser: %v", err)
	}
	memberLogin := doAuthReq(h, http.MethodPost, "/api/v1/auth/login", "", `{"username":"`+memberUser.Username+`","password":"password123"}`)
	if memberLogin.Code != http.StatusOK {
		t.Fatalf("member login = %d %s", memberLogin.Code, memberLogin.Body.String())
	}
	var memberBody struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(memberLogin.Body.Bytes(), &memberBody); err != nil || memberBody.Token == "" {
		t.Fatalf("member token = %s err=%v", memberLogin.Body.String(), err)
	}

	// Anonymous -> 401; non-admin member -> 403 on standby & write-freeze routes.
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/cluster/standby", ""},
		{http.MethodPost, "/api/v1/cluster/standby/activate", ""},
		{http.MethodGet, "/api/v1/maintenance/write-freeze", ""},
		{http.MethodPut, "/api/v1/maintenance/write-freeze", `{"frozen":true}`},
	} {
		if r := doAuthReq(h, tc.method, tc.path, "", tc.body); r.Code != http.StatusUnauthorized {
			t.Errorf("anon %s %s = %d, want 401", tc.method, tc.path, r.Code)
		}
		if r := doAuthReq(h, tc.method, tc.path, memberBody.Token, tc.body); r.Code != http.StatusForbidden {
			t.Errorf("member %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// Standby blocks all node install/check/enroll scripts with 503 CLUSTER_STANDBY_FENCED.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/install.sh"},
		{http.MethodGet, "/kube/manifest.yaml"},
		{http.MethodGet, "/kube/check.sh"},
		{http.MethodGet, "/slurm/setup.sh"},
		{http.MethodGet, "/slurm/check.sh"},
		{http.MethodGet, "/slurm/token-status"},
		{http.MethodPost, "/api/v1/kube/enroll"},
		{http.MethodPost, "/api/v1/slurm/enroll"},
	} {
		r := doAuthReq(h, tc.method, tc.path, "", "")
		if r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), messages.ErrorClusterStandbyFenced) {
			t.Errorf("fenced %s %s = %d body=%s, want 503 CLUSTER_STANDBY_FENCED", tc.method, tc.path, r.Code, r.Body.String())
		}
	}

	// Standby blocks reducing writes and mutating recovery routes like write-freeze.
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodDelete, "/api/v1/nodes/nonexistent", ""},
		{http.MethodPut, "/api/v1/maintenance/write-freeze", `{"frozen":true}`},
	} {
		r := doAuthReq(h, tc.method, tc.path, adminToken, tc.body)
		if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), messages.ErrorClusterStandbyFenced) {
			t.Errorf("fenced %s %s = %d body=%s, want 403 CLUSTER_STANDBY_FENCED", tc.method, tc.path, r.Code, r.Body.String())
		}
	}

	// Activate once -> onActivate fires once, UpdatedAt recorded.
	act1 := doAuthReq(h, http.MethodPost, "/api/v1/cluster/standby/activate", adminToken, "")
	if act1.Code != http.StatusOK {
		t.Fatalf("first activate = %d %s", act1.Code, act1.Body.String())
	}
	var st1 dto.StandbyFenceStatus
	if err := json.Unmarshal(act1.Body.Bytes(), &st1); err != nil {
		t.Fatal(err)
	}
	if activatedCount != 1 {
		t.Fatalf("onActivate count = %d, want 1", activatedCount)
	}

	// Idempotent second activate: preserves UpdatedAt and does NOT re-fire onActivate.
	act2 := doAuthReq(h, http.MethodPost, "/api/v1/cluster/standby/activate", adminToken, "")
	if act2.Code != http.StatusOK {
		t.Fatalf("second activate = %d %s", act2.Code, act2.Body.String())
	}
	var st2 dto.StandbyFenceStatus
	if err := json.Unmarshal(act2.Body.Bytes(), &st2); err != nil {
		t.Fatal(err)
	}
	if st2.UpdatedAt != st1.UpdatedAt || activatedCount != 1 {
		t.Fatalf("idempotent activate mutated state: st1=%+v st2=%+v activatedCount=%d", st1, st2, activatedCount)
	}

	// Generic settings routes must hide and refuse standby_fence / write_freeze.
	for _, key := range []string{string(store.SettingStandbyFence), string(store.SettingWriteFreeze)} {
		r := doAuthReq(h, http.MethodPut, "/api/v1/settings/"+key, adminToken, `{"value":"{}"}`)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), api.ErrorSettingHasOwnRoute) {
			t.Errorf("PUT /api/v1/settings/%s = %d %s, want 400 SETTING_HAS_OWN_ROUTE", key, r.Code, r.Body.String())
		}
	}
	allSettings := doAuthReq(h, http.MethodGet, "/api/v1/settings", adminToken, "")
	if allSettings.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/settings = %d %s", allSettings.Code, allSettings.Body.String())
	}
	if strings.Contains(allSettings.Body.String(), string(store.SettingStandbyFence)) || strings.Contains(allSettings.Body.String(), string(store.SettingWriteFreeze)) {
		t.Errorf("GET /api/v1/settings leaked reserved keys: %s", allSettings.Body.String())
	}

	// Omitted frozen field -> 400 FIELD_INVALID.
	missingFrozen := doAuthReq(h, http.MethodPut, "/api/v1/maintenance/write-freeze", adminToken, `{"reason":"missing bool"}`)
	if missingFrozen.Code != http.StatusBadRequest || !strings.Contains(missingFrozen.Body.String(), api.ErrorFieldInvalid) {
		t.Fatalf("omitted frozen = %d %s, want 400 FIELD_INVALID", missingFrozen.Code, missingFrozen.Body.String())
	}

	// Enable write-freeze, verify idempotency and strict blocking of reducing/notices/standby-activate writes.
	fr1 := doAuthReq(h, http.MethodPut, "/api/v1/maintenance/write-freeze", adminToken, `{"frozen":true,"reason":"cutover"}`)
	if fr1.Code != http.StatusOK {
		t.Fatalf("freeze 1 = %d %s", fr1.Code, fr1.Body.String())
	}
	var wf1 dto.WriteFreezeStatus
	if err := json.Unmarshal(fr1.Body.Bytes(), &wf1); err != nil {
		t.Fatal(err)
	}
	fr2 := doAuthReq(h, http.MethodPut, "/api/v1/maintenance/write-freeze", adminToken, `{"frozen":true,"reason":"cutover"}`)
	if fr2.Code != http.StatusOK {
		t.Fatalf("freeze 2 = %d %s", fr2.Code, fr2.Body.String())
	}
	var wf2 dto.WriteFreezeStatus
	if err := json.Unmarshal(fr2.Body.Bytes(), &wf2); err != nil {
		t.Fatal(err)
	}
	if wf2.UpdatedAt != wf1.UpdatedAt {
		t.Fatalf("redundant freeze overwrote UpdatedAt: %+v vs %+v", wf1, wf2)
	}
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodDelete, "/api/v1/nodes/nonexistent", ""},
		{http.MethodPost, "/api/v1/notices/read", `{}`},
		{http.MethodPost, "/api/v1/cluster/standby/activate", ""},
	} {
		r := doAuthReq(h, tc.method, tc.path, adminToken, tc.body)
		if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), messages.ErrorMaintenanceWriteFrozen) {
			t.Errorf("frozen %s %s = %d %s, want 403 MAINTENANCE_WRITE_FROZEN", tc.method, tc.path, r.Code, r.Body.String())
		}
	}
}

type staticPlatformLimiter struct{ limit api.PlatformLimit }

func (s staticPlatformLimiter) PlatformLimit() api.PlatformLimit { return s.limit }

func TestWriteFreezeUnderLockedBaseLimiterStillBlocksReducingAndRecoveryWrites(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, err := auth.NewTokenSigner("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", "password123"); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	group := replicated.NewGroup(log)
	deps := api.Deps{
		Store:      st,
		AuthSigner: signer,
		ProxyV1: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}),
		Extensions: api.ExtensionDeps{
			Platform: staticPlatformLimiter{limit: api.PlatformLimit{
				Access: featuregate.Locked,
				Notice: messages.NewProductError(messages.ErrorPlatformLocked, "platform locked", nil),
			}},
		},
	}
	if _, err := standbyfence.Wire(group, st, string(store.SettingStandbyFence), string(store.SettingWriteFreeze), log, &deps, nil); err != nil {
		t.Fatal(err)
	}
	h := api.Router(deps)
	loginRec := doAuthReq(h, http.MethodPost, "/api/v1/auth/login", "", `{"username":"admin","password":"password123"}`)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", loginRec.Code, loginRec.Body.String())
	}
	var loginBody struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginBody); err != nil {
		t.Fatal(err)
	}

	// Enable write-freeze even while base platform limiter is Locked (PUT write-freeze is a recovery route).
	if r := doAuthReq(h, http.MethodPut, "/api/v1/maintenance/write-freeze", loginBody.Token, `{"frozen":true,"reason":"locked-cutover"}`); r.Code != http.StatusOK {
		t.Fatalf("enable write-freeze under locked limiter = %d %s", r.Code, r.Body.String())
	}
	// Reducing, recovery (other than write-freeze), and notices/read writes MUST stay refused (not bypassed!).
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodDelete, "/api/v1/nodes/nonexistent", ""},
		{http.MethodPost, "/api/v1/notices/read", `{}`},
		{http.MethodPost, "/api/v1/cluster/standby/activate", ""},
	} {
		if r := doAuthReq(h, tc.method, tc.path, loginBody.Token, tc.body); r.Code != http.StatusForbidden {
			t.Errorf("locked+frozen %s %s = %d %s, want 403", tc.method, tc.path, r.Code, r.Body.String())
		}
	}
	// /v1/models stays refused by the stricter Locked base limiter.
	if r := doAuthReq(h, http.MethodGet, "/v1/models", "", ""); r.Code != http.StatusForbidden {
		t.Errorf("locked+frozen GET /v1/models = %d %s, want 403", r.Code, r.Body.String())
	}
	// Unfreeze remains allowed.
	if r := doAuthReq(h, http.MethodPut, "/api/v1/maintenance/write-freeze", loginBody.Token, `{"frozen":false}`); r.Code != http.StatusOK {
		t.Fatalf("unfreeze under locked limiter = %d %s", r.Code, r.Body.String())
	}
}

func TestStandbyAndWriteFreezeAuditNoOpV1BatchEntryProofAndEnroll(t *testing.T) {
	h, st, token, _ := newStandbyAPITestServer(t, true)

	// Single-server standby must refuse GET /api/v1/entry-proof with 503 CLUSTER_STANDBY_FENCED.
	if r := doAuthReq(h, http.MethodGet, "/api/v1/entry-proof?nonce=0123456789abcdef", "", ""); r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), messages.ErrorClusterStandbyFenced) {
		t.Fatalf("fenced GET /api/v1/entry-proof = %d body=%s, want 503 CLUSTER_STANDBY_FENCED", r.Code, r.Body.String())
	}

	// Activate twice with audit enabled: second no-op must not record AuditUnreported or duplicate events.
	if r := doAuthReq(h, http.MethodPost, "/api/v1/cluster/standby/activate", token, ""); r.Code != http.StatusOK {
		t.Fatalf("first activate = %d body=%s", r.Code, r.Body.String())
	}
	if r := doAuthReq(h, http.MethodPost, "/api/v1/cluster/standby/activate", token, ""); r.Code != http.StatusOK {
		t.Fatalf("second activate = %d body=%s", r.Code, r.Body.String())
	}

	// Over-long write-freeze reason (>512 chars) -> 400 FIELD_INVALID.
	tooLong := `{"frozen":true,"reason":"` + strings.Repeat("x", 513) + `"}`
	if r := doAuthReq(h, http.MethodPut, "/api/v1/maintenance/write-freeze", token, tooLong); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), api.ErrorFieldInvalid) {
		t.Fatalf("overlong reason = %d body=%s, want 400 FIELD_INVALID", r.Code, r.Body.String())
	}

	// Enable write-freeze twice (second is no-op) with audit enabled.
	if r := doAuthReq(h, http.MethodPut, "/api/v1/maintenance/write-freeze", token, `{"frozen":true,"reason":"cutover"}`); r.Code != http.StatusOK {
		t.Fatalf("first freeze = %d body=%s", r.Code, r.Body.String())
	}
	if r := doAuthReq(h, http.MethodPut, "/api/v1/maintenance/write-freeze", token, `{"frozen":true,"reason":"cutover"}`); r.Code != http.StatusOK {
		t.Fatalf("second freeze = %d body=%s", r.Code, r.Body.String())
	}

	// Under write-freeze, /v1/files and /v1/batches write endpoints must be blocked (403 MAINTENANCE_WRITE_FROZEN)
	// while inference (/v1/chat/completions) and GET /v1/files remain open.
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v1/files"},
		{http.MethodDelete, "/v1/files/f-1"},
		{http.MethodPost, "/v1/batches"},
		{http.MethodPost, "/v1/batches/b-1/cancel"},
		{http.MethodPost, "/serve/qwen/v1/files"},
		{http.MethodDelete, "/serve/qwen/v1/files/f-1"},
		{http.MethodPost, "/serve/qwen/v1/batches"},
		{http.MethodPost, "/serve/qwen/v1/batches/b-1/cancel"},
		{http.MethodPost, "/v1/%66iles"},
		{http.MethodPost, "/v1/%62atches"},
	} {
		r := doAuthReq(h, tc.method, tc.path, "", "{}")
		if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), messages.ErrorMaintenanceWriteFrozen) {
			t.Errorf("frozen %s %s = %d body=%s, want 403 MAINTENANCE_WRITE_FROZEN", tc.method, tc.path, r.Code, r.Body.String())
		}
	}
	if r := doAuthReq(h, http.MethodGet, "/v1/files", "", ""); r.Code != http.StatusOK {
		t.Errorf("frozen GET /v1/files = %d body=%s, want 200", r.Code, r.Body.String())
	}
	if r := doAuthReq(h, http.MethodPost, "/v1/chat/completions", "", `{}`); r.Code != http.StatusOK {
		t.Errorf("frozen POST /v1/chat/completions = %d body=%s, want 200", r.Code, r.Body.String())
	}
	if r := doAuthReq(h, http.MethodPost, "/serve/qwen/v1/chat/completions", "", `{}`); r.Code != http.StatusOK {
		t.Errorf("frozen POST /serve/qwen/v1/chat/completions = %d body=%s, want 200", r.Code, r.Body.String())
	}

	// Agent enrollment POST under write-freeze must return 403 MAINTENANCE_WRITE_FROZEN, not 401.
	if r := doAuthReq(h, http.MethodPost, "/api/v1/kube/enroll", "", `{}`); r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), messages.ErrorMaintenanceWriteFrozen) {
		t.Fatalf("frozen POST /api/v1/kube/enroll = %d body=%s, want 403 MAINTENANCE_WRITE_FROZEN", r.Code, r.Body.String())
	}

	if counters, ok := st.AuditCounters(); !ok || counters.Unreported != 0 {
		t.Fatalf("AuditCounters = (%+v, %v), want Unreported=0", counters, ok)
	}
}
