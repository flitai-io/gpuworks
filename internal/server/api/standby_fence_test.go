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
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/replicated"
	"gpuworks.ai/gpuworks/internal/server/standbyfence"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func newStandbyAPITestServer(t *testing.T, initialFenced bool) (http.Handler, *store.Store, string, *standbyfence.Controller) {
	t.Helper()
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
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
		ProxyV1: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}),
	}
	ctrl, err := standbyfence.Wire(group, st, string(store.SettingStandbyFence), string(store.SettingWriteFreeze), log, &deps)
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
