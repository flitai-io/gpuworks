package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/provider"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func decodeAPIErrorBody(t *testing.T, rec *httptest.ResponseRecorder) (code, msg string, params map[string]any) {
	t.Helper()
	var body struct {
		Code   string         `json:"code"`
		Error  string         `json:"error"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return body.Code, body.Error, body.Params
}

// GWKS-1239: GET /nodes/{uuid}/fs returns 404 NOT_FOUND for a nonexistent node
// and keeps 409 NODE_OFFLINE for an existing node whose agent is disconnected.
func TestNodeFSListNotFoundVsOffline(t *testing.T) {
	st, signer, token := monitorTestToken(t)
	if _, err := st.RegisterNode("existing-node", store.HashToken("tok"), "existing"); err != nil {
		t.Fatal(err)
	}
	var called []string
	router := Router(Deps{
		Store:      st,
		AuthSigner: signer,
		CallNode: func(_ context.Context, uuid, method string, _ any) (json.RawMessage, error) {
			called = append(called, uuid+":"+method)
			return nil, messages.NewProductError(messages.ErrorNodeOffline, "node not connected: "+uuid, map[string]any{"node": uuid})
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/does-not-exist-xyz/fs?path=/", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	code, _, _ := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
		t.Fatalf("unknown node /fs = %d %s, want 404 %s", rec.Code, rec.Body.String(), messages.ErrorNotFound)
	}
	if len(called) != 0 {
		t.Fatalf("CallNode called for unknown node: %v", called)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/nodes/existing-node/fs?path=/", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	code, _, params := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusConflict || code != messages.ErrorNodeOffline || params["node"] != "existing-node" {
		t.Fatalf("offline existing node /fs = %d %s, want 409 %s", rec.Code, rec.Body.String(), messages.ErrorNodeOffline)
	}
}

type failingProviderDriver struct{ err error }

func (d failingProviderDriver) Name() string { return "failing-vendor" }
func (d failingProviderDriver) Capabilities() provider.Capabilities {
	return provider.Capabilities{CanListInstances: true, CanCreate: true, CanDelete: true, CanPowerControl: true, CanInstallAgent: true}
}
func (d failingProviderDriver) ValidateCredentials(context.Context, provider.Credentials) error {
	return nil
}
func (d failingProviderDriver) ListInstances(context.Context, provider.Credentials) ([]provider.Instance, error) {
	return nil, d.err
}
func (d failingProviderDriver) PowerState(context.Context, provider.Credentials, string) (provider.PowerState, error) {
	return provider.PowerUnknown, d.err
}
func (d failingProviderDriver) PowerOn(context.Context, provider.Credentials, string) error {
	return d.err
}
func (d failingProviderDriver) PowerOff(context.Context, provider.Credentials, string) error {
	return d.err
}
func (d failingProviderDriver) CreateInstance(context.Context, provider.Credentials, provider.CreateInstanceRequest) (provider.Instance, error) {
	return provider.Instance{}, d.err
}
func (d failingProviderDriver) DeleteInstance(context.Context, provider.Credentials, string) error {
	return d.err
}
func (d failingProviderDriver) ResizeInstance(context.Context, provider.Credentials, string, provider.ResizeInstanceRequest) error {
	return d.err
}
func (d failingProviderDriver) InstallAgent(context.Context, provider.Credentials, provider.InstallRequest) error {
	return d.err
}

// GWKS-1244 & GWKS-1245: Cloud provider account write routes return 404
// NOT_FOUND (not 424 FAILED_DEPENDENCY) for nonexistent/non-numeric account
// IDs while preserving 424 for real upstream failures; GET /providers/{id}/instances
// returns 404 for nonexistent/invalid IDs and 200 empty list for an existing
// account with no instances.
func TestProviderMissingAccountStatusConsistency(t *testing.T) {
	st, signer, adminToken := monitorTestToken(t)
	memberToken, err := managementSessionTestToken(t, st, signer, auth.Claims{Username: "member-p", Role: "user"})
	if err != nil {
		t.Fatal(err)
	}
	box, err := auth.NewSecretbox("test-master")
	if err != nil {
		t.Fatal(err)
	}
	svc := provider.NewService(st, box)
	svc.SetDriver(failingProviderDriver{err: errors.New("upstream vendor 503")})
	existing, err := svc.Add(context.Background(), "failing-vendor", "acct-1", provider.Credentials{APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}

	router := Router(Deps{Store: st, AuthSigner: signer, Providers: svc})
	send := func(token, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// GWKS-1244: all 6 account-level write routes return 404 for missing and non-numeric IDs.
	writeRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/providers/%s/sync", `{}`},
		{http.MethodPost, "/api/v1/providers/%s/instances", `{"name":"ut-x"}`},
		{http.MethodPost, "/api/v1/providers/%s/install", `{"server_url":"https://gw.example","external_id":"i-nope"}`},
		{http.MethodDelete, "/api/v1/providers/%s/instances/i-nope", ``},
		{http.MethodPost, "/api/v1/providers/%s/instances/i-nope/power", `{"action":"on"}`},
		{http.MethodPost, "/api/v1/providers/%s/instances/i-nope/resize", `{"gpu_count":1}`},
	}
	for _, badID := range []string{"999999", "abc"} {
		for _, r := range writeRoutes {
			path := fmt.Sprintf(r.path, badID)
			rec := send(adminToken, r.method, path, r.body)
			code, _, _ := decodeAPIErrorBody(t, rec)
			if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
				t.Errorf("%s %s = %d %s, want 404 %s", r.method, path, rec.Code, rec.Body.String(), messages.ErrorNotFound)
			}
		}
	}
	// Existing account with upstream failure still returns 424 FAILED_DEPENDENCY.
	for _, r := range writeRoutes {
		path := fmt.Sprintf(r.path, fmt.Sprint(existing.ID))
		rec := send(adminToken, r.method, path, r.body)
		code, _, _ := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusFailedDependency || code != "FAILED_DEPENDENCY" {
			t.Errorf("existing account upstream failure %s %s = %d %s, want 424 FAILED_DEPENDENCY", r.method, path, rec.Code, rec.Body.String())
		}
	}

	// GWKS-1245: GET /providers/{id}/instances returns 404 for missing/invalid IDs (admin & member).
	for _, tok := range []string{adminToken, memberToken} {
		for _, badID := range []string{"999999", "abc", "-1", "0"} {
			path := "/api/v1/providers/" + badID + "/instances"
			rec := send(tok, http.MethodGet, path, "")
			code, _, _ := decodeAPIErrorBody(t, rec)
			if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
				t.Errorf("GET %s = %d %s, want 404 %s", path, rec.Code, rec.Body.String(), messages.ErrorNotFound)
			}
		}
	}
	// Existing account with no instances returns 200 empty list.
	rec := send(adminToken, http.MethodGet, fmt.Sprintf("/api/v1/providers/%d/instances", existing.ID), "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"items":[],"total":0}` {
		t.Fatalf("GET existing provider instances = %d %s, want 200 empty list", rec.Code, rec.Body.String())
	}
}

// GWKS-1246: POST /storages/probe returns 404 NOT_FOUND naming the missing
// node_uuid (including mixed case) and keeps 409 STORAGE_PROBE_FAILED when no
// online node exists for an unnamed probe.
func TestStorageProbeUnknownNodeReturns404WithNodeParam(t *testing.T) {
	st, signer, token := monitorTestToken(t)
	router := Router(Deps{
		Store:      st,
		AuthSigner: signer,
		Online:     func(string) bool { return false },
		CallNode: func(context.Context, string, string, any) (json.RawMessage, error) {
			t.Fatal("CallNode must not run for an unknown node")
			return nil, nil
		},
	})
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/storages/probe", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	for _, tc := range []struct {
		name string
		body string
		node string
	}{
		{"local", `{"type":"local","path":"/tmp/ut-probe","node_uuid":"nope-node"}`, "nope-node"},
		{"nfs", `{"type":"nfs","name":"ut-probe","export":"127.0.0.1:/tmp","node_uuid":"nope-node"}`, "nope-node"},
		{"uppercase", `{"type":"local","path":"/tmp/ut-probe","node_uuid":"NOPE-NODE"}`, "NOPE-NODE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := post(tc.body)
			code, msg, params := decodeAPIErrorBody(t, rec)
			if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound || params["node"] != tc.node || !strings.Contains(msg, tc.node) {
				t.Fatalf("probe %s = %d %s, want 404 %s naming %q", tc.name, rec.Code, rec.Body.String(), messages.ErrorNotFound, tc.node)
			}
		})
	}

	// Empty node_uuid with no online nodes keeps 409 STORAGE_PROBE_FAILED.
	rec := post(`{"type":"local","path":"/tmp/ut-probe","node_uuid":""}`)
	code, _, _ := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusConflict || code != messages.ErrorStorageProbeFailed {
		t.Fatalf("probe without online node = %d %s, want 409 %s", rec.Code, rec.Body.String(), messages.ErrorStorageProbeFailed)
	}
}

// GWKS-1247: GET /updates/server/versions rejects missing, empty, and unknown
// channel values with 400 UPDATE_CHANNEL_INVALID (params.channel), and reserves
// 409 SERVER_UPGRADE_SELECTION_CHANGED for a valid channel different from the
// saved one.
func TestServerVersionChoicesChannelValidation(t *testing.T) {
	ch := newTestChannel(t)
	ch.index.Channel = "nightly"
	ch.publishServer("v26.99.0-nightly.1")
	ch.sign()
	server := &upgradingServer{StaticServerSettings: StaticServerSettings{Channel: "nightly"}}
	run := newUpgradeRun(t, server, ch)

	for _, tc := range []struct {
		name        string
		path        string
		wantChannel string
	}{
		{"missing", "/api/v1/updates/server/versions", ""},
		{"empty", "/api/v1/updates/server/versions?channel=", ""},
		{"unknown", "/api/v1/updates/server/versions?channel=nope", "nope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := run.do(http.MethodGet, tc.path, "", "")
			code, _, params := decodeAPIErrorBody(t, rec)
			if rec.Code != http.StatusBadRequest || code != ErrorUpdateChannelInvalid || params["channel"] != tc.wantChannel {
				t.Fatalf("GET %s = %d %s, want 400 %s channel=%q", tc.path, rec.Code, rec.Body.String(), ErrorUpdateChannelInvalid, tc.wantChannel)
			}
		})
	}

	// Valid channel different from saved ("nightly") keeps 409 SERVER_UPGRADE_SELECTION_CHANGED.
	rec := run.do(http.MethodGet, "/api/v1/updates/server/versions?channel=release", "", "")
	code, _, _ := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusConflict || code != ErrorUpgradeSelectionChanged {
		t.Fatalf("mismatched valid channel = %d %s, want 409 %s", rec.Code, rec.Body.String(), ErrorUpgradeSelectionChanged)
	}

	// Matching saved channel returns 200.
	rec = run.do(http.MethodGet, "/api/v1/updates/server/versions?channel=nightly", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("matching channel = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// GWKS-1253: GET /deployments/{id}/events returns 404 NOT_FOUND for a
// nonexistent deployment or another tenant's deployment (live or deleted),
// while returning 200 for a live deployment with no events in the window and
// preserving timelines of deleted deployments in the caller's tenant.
func TestDeploymentEventsNotFoundAndDeletedHistory(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "dep_events_404"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	signer, err := auth.NewTokenSigner(filepath.Join(t.TempDir(), "auth-secret"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", "admin-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	team2, err := st.CreateTenant(context.Background(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), store.NewTenant{Slug: "team-two", Name: "Team Two"}, func() *store.TenantLimit { return nil })
	if err != nil {
		t.Fatal(err)
	}
	team2ID := team2.Tenant.ID
	member2User, _, err := st.InTenant(team2ID).CreateExternalUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "member2", "acme", "corp:2")
	if err != nil {
		t.Fatal(err)
	}
	admin1, err := managementSessionTestToken(t, st, signer, auth.Claims{Username: "admin1", Role: auth.RoleAdmin, TenantID: uint(store.DefaultTenantID)})
	if err != nil {
		t.Fatal(err)
	}
	member2, err := managementSessionTestToken(t, st, signer, auth.Claims{UserID: member2User.ID, Username: member2User.Username, Role: "user", TenantID: uint(team2ID)})
	if err != nil {
		t.Fatal(err)
	}

	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/m", Revision: "main", Name: "m"})
	if err != nil {
		t.Fatal(err)
	}
	dep1, err := createDeployment(st, &store.Deployment{TenantID: store.DefaultTenantID, Name: "d1", ModelID: model.ID, Engine: "vllm", Image: "img:1", Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	st.AddDeploymentEventCode(store.DefaultTenantID, dep1.ID, store.EventKindSchedule, store.EventDeploymentUnschedulable, map[string]any{"reason": "no_gpu"})
	dep2, err := createDeployment(st, &store.Deployment{TenantID: team2ID, OwnerAccountID: member2User.ID, Name: "d2", ModelID: model.ID, Engine: "vllm", Image: "img:1", Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	st.AddDeploymentEventCode(team2ID, dep2.ID, store.EventKindSchedule, store.EventDeploymentUnschedulable, map[string]any{"reason": "no_gpu"})

	router := Router(Deps{Store: st, AuthSigner: signer})
	get := func(token, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Never-existed deployment ID returns 404 (with or without cursor/window).
	for _, path := range []string{
		"/api/v1/deployments/999999/events",
		"/api/v1/deployments/999999/events?before=10",
		"/api/v1/deployments/999999/events?since=2026-01-01T00:00:00Z",
	} {
		rec := get(admin1, path)
		code, _, _ := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
			t.Errorf("GET %s = %d %s, want 404 %s", path, rec.Code, rec.Body.String(), messages.ErrorNotFound)
		}
	}

	// Another tenant's live deployment returns 404.
	rec := get(admin1, fmt.Sprintf("/api/v1/deployments/%d/events", dep2.ID))
	code, _, _ := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
		t.Fatalf("other tenant live deployment = %d %s, want 404", rec.Code, rec.Body.String())
	}

	// Caller's live deployment with an empty future time window still returns 200 empty list.
	rec = get(admin1, fmt.Sprintf("/api/v1/deployments/%d/events?since=2099-01-01T00:00:00Z", dep1.ID))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Fatalf("empty window on existing deployment = %d %s, want 200 empty items", rec.Code, rec.Body.String())
	}

	// Deleted deployment still returns 200 with its timeline in its own tenant,
	// and 404 in another tenant.
	if err := st.DeleteDeployment(dep2.ID); err != nil {
		t.Fatal(err)
	}
	rec = get(member2, fmt.Sprintf("/api/v1/deployments/%d/events", dep2.ID))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), store.EventDeploymentUnschedulable) {
		t.Fatalf("deleted deployment own tenant = %d %s, want 200 with history", rec.Code, rec.Body.String())
	}
	rec = get(admin1, fmt.Sprintf("/api/v1/deployments/%d/events", dep2.ID))
	code, _, _ = decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
		t.Fatalf("deleted deployment other tenant = %d %s, want 404", rec.Code, rec.Body.String())
	}
}

type stubNotFoundModelTransfers struct {
	err error
}

func (s stubNotFoundModelTransfers) Sync(context.Context, uint, string, string, int) (*store.ModelFile, error) {
	return nil, s.err
}
func (s stubNotFoundModelTransfers) Probe(context.Context, uint, string, string) error { return s.err }
func (s stubNotFoundModelTransfers) Cancel(context.Context, uint, string) (*store.ModelFile, error) {
	return nil, s.err
}
func (s stubNotFoundModelTransfers) Copy(context.Context, uint, store.FileRef, store.FileRef, int) (*store.ModelFile, error) {
	return nil, s.err
}
func (s stubNotFoundModelTransfers) RetryCacheCopy(context.Context, store.FileRef) error {
	return s.err
}

// GWKS-1251 (API layer): all image/model node transfer routes map wrapped
// store.ErrNotFound to 404 NOT_FOUND preserving object params, while keeping
// non-NotFound errors as 409 CONFLICT.
func TestTransferRoutesMapNotFoundTo404AndStateConflictsTo409(t *testing.T) {
	st, signer, token := monitorTestToken(t)
	notFoundErr := messages.WrapProductError(messages.ErrorNotFound, "node nope not found", map[string]any{"node": "nope"}, store.ErrNotFound)
	conflictErr := errors.New("target node is offline")

	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		wantNode   string
	}{
		{"missing object", notFoundErr, http.StatusNotFound, messages.ErrorNotFound, "nope"},
		{"state conflict", conflictErr, http.StatusConflict, messages.ErrorConflict, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := Router(Deps{
				Store:      st,
				AuthSigner: signer,
				ImageFetch: ImageFetchHooks{
					Pull: func(context.Context, uint, string, imagecatalog.FetchRequest) (*store.ImageNode, error) {
						return nil, tc.err
					},
					Cancel: func(context.Context, uint, string) (*store.ImageNode, error) { return nil, tc.err },
					Remove: func(context.Context, uint, string) (*store.ImageNode, error) { return nil, tc.err },
				},
				PeerSync: PeerSyncHooks{
					SyncImageWithRate: func(context.Context, uint, string, string, int64) (*store.ImageNode, error) { return nil, tc.err },
					ProbeImageResult: func(context.Context, uint, string, string) (proto.ImageSyncCopyResult, error) {
						return proto.ImageSyncCopyResult{}, tc.err
					},
				},
				InspectImage: func(context.Context, uint, string) (proto.ImageInspectResult, error) {
					return proto.ImageInspectResult{}, tc.err
				},
				ModelTransfers: stubNotFoundModelTransfers{err: tc.err},
			})

			routes := []struct {
				method string
				path   string
				body   string
			}{
				{http.MethodPost, "/api/v1/images/999999/nodes/nope/sync", `{}`},
				{http.MethodPost, "/api/v1/images/999999/nodes/nope/sync", `{"source_node":"src"}`},
				{http.MethodPost, "/api/v1/images/999999/nodes/nope/sync/probe", `{"source_node":"src"}`},
				{http.MethodPost, "/api/v1/images/999999/nodes/nope/sync/retry", `{}`},
				{http.MethodPost, "/api/v1/images/999999/nodes/nope/cancel", `{}`},
				{http.MethodPost, "/api/v1/images/999999/nodes/nope/inspect", `{}`},
				{http.MethodDelete, "/api/v1/images/999999/nodes/nope", ``},
				{http.MethodPost, "/api/v1/models/999999/nodes/nope/sync", `{}`},
				{http.MethodPost, "/api/v1/models/999999/nodes/nope/sync/probe", `{"source_node":"src"}`},
				{http.MethodPost, "/api/v1/models/999999/nodes/nope/sync/cancel", `{}`},
			}
			for _, r := range routes {
				req := httptest.NewRequest(r.method, r.path, strings.NewReader(r.body))
				req.Header.Set("Authorization", "Bearer "+token)
				if r.body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				code, _, params := decodeAPIErrorBody(t, rec)
				if rec.Code != tc.wantStatus || code != tc.wantCode {
					t.Errorf("%s %s (%s) = %d %s, want %d %s", r.method, r.path, r.body, rec.Code, rec.Body.String(), tc.wantStatus, tc.wantCode)
				}
				if tc.wantNode != "" && params["node"] != tc.wantNode {
					t.Errorf("%s %s params = %v, want node=%q", r.method, r.path, params, tc.wantNode)
				}
			}
		})
	}

	// source="url" checks declaredArchiveURL before ImageFetch.Pull and names image_id on 404.
	router := Router(Deps{
		Store:      st,
		AuthSigner: signer,
		ImageFetch: ImageFetchHooks{
			Pull: func(context.Context, uint, string, imagecatalog.FetchRequest) (*store.ImageNode, error) {
				t.Fatal("Pull must not run when declaredArchiveURL finds no image")
				return nil, nil
			},
		},
	})
	for _, path := range []string{
		"/api/v1/images/999999/nodes/nope/sync",
		"/api/v1/images/999999/nodes/nope/sync/retry",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"source":"url","archive_url":"https://archive.example/img.tar"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		code, msg, params := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound || params["image_id"] != float64(999999) || !strings.Contains(msg, "999999") {
			t.Errorf("POST %s (source=url) = %d %s, want 404 %s image_id=999999", path, rec.Code, rec.Body.String(), messages.ErrorNotFound)
		}
	}
}
