package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/proxy"
	"gpuworks.ai/gpuworks/internal/server/proxy/storeplane"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

type playgroundPortHub struct {
	addrs map[string]string
}

func (h playgroundPortHub) Online(string) bool       { return true }
func (h playgroundPortHub) Reconnecting(string) bool { return false }
func (h playgroundPortHub) OpenTunnel(ctx context.Context, _, dst string) (net.Conn, error) {
	addr, ok := h.addrs[dst]
	if !ok {
		return nil, fmt.Errorf("unexpected tunnel %s", dst)
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
}

// Non-default tenant callers reaching /playground/models,
// /playground/openapi.json and /playground/v1/* see and invoke only their own
// tenant's deployments (never another tenant's deployments or pinned
// instances, and never platform-configured external AI provider models).
func TestTenantPlaygroundCatalogAndOpenAPIStayInTheCallersTenant(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "playground_tenant_test"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if err := st.DB().Create(&store.Tenant{ID: 2, Slug: "branch", Name: "Branch"}).Error; err != nil {
		t.Fatal(err)
	}
	t1Admin := createAccount(t, st, store.DefaultTenantID, "t1-admin", auth.RoleAdmin)
	t2Admin := createAccount(t, st, 2, "t2-admin", auth.RoleAdmin)
	t2Member := createAccount(t, st, 2, "t2-member", "user")

	// Distinct upstreams per deployment so we verify exact routing for shared served names.
	serveTag := func(tag string) (*httptest.Server, string) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/openapi.json" {
				_, _ = fmt.Fprintf(w, `{"openapi":"3.1.0","info":{"title":%q}}`, tag)
				return
			}
			_, _ = fmt.Fprintf(w, `{"served_by":%q}`, tag)
		}))
		t.Cleanup(srv.Close)
		return srv, strings.TrimPrefix(srv.URL, "http://")
	}
	_, addrT1Alpha := serveTag("t1-alpha")
	_, addrT1Beta := serveTag("t1-beta")
	_, addrT2Alpha := serveTag("t2-alpha")
	_, addrT2Gamma := serveTag("t2-gamma")

	var extHits atomic.Int32
	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		extHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"served_by":"external-provider"}`))
	}))
	t.Cleanup(extSrv.Close)

	model, err := st.UpsertModel(&store.Model{
		Source: "huggingface", SourceID: "acme/chat", Revision: "main", Name: "chat",
		Operations: `[{"type":"openai.chat","endpoint":"/v1/chat/completions"}]`, InputModalities: `["text"]`,
	})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("pg-tenant-node", store.HashToken("tok"), "pg-tenant-node")
	if err != nil {
		t.Fatal(err)
	}
	addDep := func(tenant store.TenantID, owner uint, name, uuid string, port int) *store.Deployment {
		t.Helper()
		dep, err := createDeployment(st, &store.Deployment{
			TenantID: tenant, OwnerAccountID: owner, Name: fmt.Sprintf("t%d-%s", tenant, name),
			ModelID: model.ID, NodeID: node.ID, ServedName: name, Engine: "vllm", State: store.DeployActive,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateInstance(&store.Instance{
			TenantID: tenant, UUID: uuid, DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: port, Ports: "[" + strconv.Itoa(port) + "]",
		}); err != nil {
			t.Fatal(err)
		}
		return dep
	}
	t1Alpha := addDep(store.DefaultTenantID, t1Admin.ID, "alpha", "inst-t1-alpha", 31001)
	_ = addDep(store.DefaultTenantID, t1Admin.ID, "beta", "inst-t1-beta", 31002)
	t2Alpha := addDep(2, t2Admin.ID, "alpha", "inst-t2-alpha", 31003)
	t2Gamma := addDep(2, t2Admin.ID, "gamma", "inst-t2-gamma", 31004)

	box, err := auth.NewSecretbox("playground-tenant-api-secret")
	if err != nil {
		t.Fatal(err)
	}
	encKey, err := store.EncryptAIKey(box, "ext-api-key")
	if err != nil {
		t.Fatal(err)
	}
	extCfg, err := st.CreateAIConfig(&store.AIConfig{
		Name: "PlatformExternal", Preset: "custom", BaseURL: extSrv.URL + "/v1", APIKey: encKey, Model: "GPT-5",
	})
	if err != nil {
		t.Fatal(err)
	}

	hub := playgroundPortHub{addrs: map[string]string{
		"127.0.0.1:31001": addrT1Alpha,
		"127.0.0.1:31002": addrT1Beta,
		"127.0.0.1:31003": addrT2Alpha,
		"127.0.0.1:31004": addrT2Gamma,
	}}
	p := proxy.New(storeplane.New(st), network.New(st, network.StoreCatalog{Store: st}), hub, nil, 0)
	t.Cleanup(p.Close)

	signer, err := auth.NewTokenSigner("playground-tenant-jwt-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{
		Store:        st,
		AuthSigner:   signer,
		PlaygroundV1: p.PlaygroundHandler(box),
	})

	sessionOf := func(u *store.User) string {
		t.Helper()
		_, sess, err := st.CreateManagementSession(context.Background(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), u, time.Hour, 24*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		tok, err := signer.Sign(auth.Claims{UserID: u.ID, Username: u.Username, Role: u.Role, SessionID: sess.TokenHash, TenantID: uint(u.TenantID)})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	t1Tok := sessionOf(t1Admin)
	t2AdminTok := sessionOf(t2Admin)
	t2MemberTok := sessionOf(t2Member)

	doReq := func(tok, method, path, body, pin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if pin != "" {
			req.Header.Set("X-GPUWorks-Instance", pin)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. /playground/models returns only the caller's tenant's deployments and never external AI configs.
	for _, tc := range []struct {
		name string
		tok  string
		want map[string]uint
	}{
		{"default tenant", t1Tok, map[string]uint{"alpha": t1Alpha.ID}},
		{"tenant 2 admin", t2AdminTok, map[string]uint{"alpha": t2Alpha.ID, "gamma": t2Gamma.ID}},
		{"tenant 2 member", t2MemberTok, map[string]uint{"alpha": t2Alpha.ID, "gamma": t2Gamma.ID}},
	} {
		rec := doReq(tc.tok, http.MethodGet, "/api/v1/playground/models", "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s /playground/models = %d %s", tc.name, rec.Code, rec.Body)
		}
		var catalog dto.PlaygroundCatalog
		if err := json.Unmarshal(rec.Body.Bytes(), &catalog); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rec.Body.String(), "external:") || strings.Contains(rec.Body.String(), "GPT-5") {
			t.Fatalf("%s catalog exposed external AI config: %s", tc.name, rec.Body)
		}
		got := map[string]uint{}
		for _, m := range catalog.Models {
			got[m.ID] = m.DeploymentID
		}
		if tc.name == "default tenant" {
			if len(got) != 2 || got["alpha"] != t1Alpha.ID || got["beta"] == 0 || got["gamma"] != 0 {
				t.Fatalf("default tenant catalog = %v", got)
			}
		} else {
			if len(got) != len(tc.want) || got["alpha"] != t2Alpha.ID || got["gamma"] != t2Gamma.ID {
				t.Fatalf("%s catalog = %v, want %v", tc.name, got, tc.want)
			}
		}
	}

	// 2. /playground/openapi.json runs with the caller's claims and stays inside their tenant.
	for _, tok := range []string{t2AdminTok, t2MemberTok} {
		rec := doReq(tok, http.MethodGet, "/api/v1/playground/openapi.json?model=alpha", "", "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"t2-alpha"`) {
			t.Fatalf("tenant 2 openapi(alpha) = %d %s, want t2-alpha", rec.Code, rec.Body)
		}
		rec = doReq(tok, http.MethodGet, "/api/v1/playground/openapi.json?model=gamma", "", "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"t2-gamma"`) {
			t.Fatalf("tenant 2 openapi(gamma) = %d %s, want t2-gamma", rec.Code, rec.Body)
		}
		rec = doReq(tok, http.MethodGet, "/api/v1/playground/openapi.json?model=beta", "", "")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), proxy.ErrorModelNotFound) {
			t.Fatalf("tenant 2 openapi(beta) = %d %s, want 404 %s", rec.Code, rec.Body, proxy.ErrorModelNotFound)
		}
		rec = doReq(tok, http.MethodGet, "/api/v1/playground/openapi.json?model=alpha", "", "inst-t1-alpha")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), proxy.ErrorInstanceNotFound) {
			t.Fatalf("tenant 2 openapi pinning t1 instance = %d %s, want 404 %s", rec.Code, rec.Body, proxy.ErrorInstanceNotFound)
		}
		rec = doReq(tok, http.MethodGet, fmt.Sprintf("/api/v1/playground/openapi.json?model=external:%d:GPT-5", extCfg.ID), "", "")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), proxy.ErrorExternalModelNotFound) {
			t.Fatalf("tenant 2 openapi(external) = %d %s, want 404 %s", rec.Code, rec.Body, proxy.ErrorExternalModelNotFound)
		}
	}
	if rec := doReq(t1Tok, http.MethodGet, "/api/v1/playground/openapi.json?model=alpha", "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"t1-alpha"`) {
		t.Fatalf("default tenant openapi(alpha) = %d %s, want t1-alpha", rec.Code, rec.Body)
	}

	// 3. /playground/v1/chat/completions stays inside the caller's tenant and blocks external models outside tenant 1.
	extBody := fmt.Sprintf(`{"model":"external:%d:GPT-5","messages":[{"role":"user","content":"hi"}]}`, extCfg.ID)
	for _, tok := range []string{t2AdminTok, t2MemberTok} {
		rec := doReq(tok, http.MethodPost, "/api/v1/playground/v1/chat/completions", `{"model":"alpha","messages":[]}`, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"t2-alpha"`) {
			t.Fatalf("tenant 2 chat(alpha) = %d %s, want t2-alpha", rec.Code, rec.Body)
		}
		rec = doReq(tok, http.MethodPost, "/api/v1/playground/v1/chat/completions", `{"model":"beta","messages":[]}`, "")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), proxy.ErrorModelNotFound) {
			t.Fatalf("tenant 2 chat(beta) = %d %s, want 404 %s", rec.Code, rec.Body, proxy.ErrorModelNotFound)
		}
		rec = doReq(tok, http.MethodPost, "/api/v1/playground/v1/chat/completions", extBody, "")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), proxy.ErrorExternalModelNotFound) {
			t.Fatalf("tenant 2 chat(external) = %d %s, want 404 %s", rec.Code, rec.Body, proxy.ErrorExternalModelNotFound)
		}
	}
	if extHits.Load() != 0 {
		t.Fatalf("external provider was reached %d times by non-default tenant", extHits.Load())
	}
	// Default tenant caller can still invoke external AI models.
	if rec := doReq(t1Tok, http.MethodPost, "/api/v1/playground/v1/chat/completions", extBody, ""); rec.Code != http.StatusOK || extHits.Load() != 1 {
		t.Fatalf("default tenant chat(external) = %d hits=%d body=%s", rec.Code, extHits.Load(), rec.Body)
	}

	// 4. /playground/v1/tokenize stays inside the caller's tenant and blocks external models.
	extTokBody := fmt.Sprintf(`{"model":"external:%d:GPT-5","prompt":"hi"}`, extCfg.ID)
	for _, tok := range []string{t2AdminTok, t2MemberTok} {
		rec := doReq(tok, http.MethodPost, "/api/v1/playground/v1/tokenize", `{"model":"alpha","prompt":"hi"}`, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"t2-alpha"`) {
			t.Fatalf("tenant 2 tokenize(alpha) = %d %s, want t2-alpha", rec.Code, rec.Body)
		}
		rec = doReq(tok, http.MethodPost, "/api/v1/playground/v1/tokenize", `{"model":"beta","prompt":"hi"}`, "")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), proxy.ErrorModelNotFound) {
			t.Fatalf("tenant 2 tokenize(beta) = %d %s, want 404 %s", rec.Code, rec.Body, proxy.ErrorModelNotFound)
		}
		rec = doReq(tok, http.MethodPost, "/api/v1/playground/v1/tokenize", `{"model":"alpha","prompt":"hi"}`, "inst-t1-alpha")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), proxy.ErrorInstanceNotFound) {
			t.Fatalf("tenant 2 tokenize pinning t1 instance = %d %s, want 404 %s", rec.Code, rec.Body, proxy.ErrorInstanceNotFound)
		}
		rec = doReq(tok, http.MethodPost, "/api/v1/playground/v1/tokenize", extTokBody, "")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), proxy.ErrorExternalModelNotFound) {
			t.Fatalf("tenant 2 tokenize(external) = %d %s, want 404 %s", rec.Code, rec.Body, proxy.ErrorExternalModelNotFound)
		}
	}
	if extHits.Load() != 1 {
		t.Fatalf("external provider was reached by non-default tenant tokenize: hits=%d", extHits.Load())
	}
}
