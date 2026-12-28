package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// H1: evictModelNode rejects non-empty invalid storage_id query params with
// 400 FIELD_INVALID instead of falling back to 0 (default storage).
func TestEvictModelNodeRejectsInvalidStorageIDQuery(t *testing.T) {
	st, signer, token := monitorTestToken(t)
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/h1", Revision: "main", Name: "h1"})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("h1-node", store.HashToken("tok"), "h1-node")
	if err != nil {
		t.Fatal(err)
	}
	ref := store.FileRef{ModelID: model.ID, NodeID: node.ID, StorageID: st.DefaultLocalStorageID()}
	if _, err := st.UpsertModelFile(&store.ModelFile{
		ModelID: ref.ModelID, NodeID: ref.NodeID, StorageID: ref.StorageID,
		Path: "org/h1", State: proto.MFPresent,
	}); err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{
		Store:      st,
		AuthSigner: signer,
		CallNode: func(context.Context, string, string, any) (json.RawMessage, error) {
			t.Fatal("CallNode must not run for invalid storage_id")
			return nil, nil
		},
	})
	for _, raw := range []string{"abc", "0", "-1", "999999999999999999999999"} {
		path := fmt.Sprintf("/api/v1/models/%d/nodes/%s?storage_id=%s", model.ID, node.UUID, raw)
		req := httptest.NewRequest(http.MethodDelete, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		code, _, params := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusBadRequest || code != messages.ErrorFieldInvalid || params["field"] != "storage_id" {
			t.Fatalf("DELETE %s = %d %s, want 400 FIELD_INVALID field=storage_id", path, rec.Code, rec.Body.String())
		}
	}
	// Default storage file must remain untouched.
	if _, err := st.ModelFileAt(ref); err != nil {
		t.Fatalf("default storage model file was evicted: %v", err)
	}
}

// H2: PUT /compute-container-shared-dirs/{id} with non-numeric or 0 id returns
// 404 NOT_FOUND and never creates a new row.
func TestUpdateComputeContainerSharedDirRejectsZeroOrNonNumericID(t *testing.T) {
	rig := newTokenRig(t, withEveryCoreMount)
	t.Cleanup(func() { _ = rig.st.Close() })
	body := fmt.Sprintf(`{"name":"datasets","storage_id":%d,"path":"datasets","read_only":true}`, rig.st.DefaultLocalStorageID())
	for _, badID := range []string{"abc", "0", "-1"} {
		rec := rig.do(rig.session, http.MethodPut, "/api/v1/compute-container-shared-dirs/"+badID, body)
		code, _, _ := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
			t.Fatalf("PUT /compute-container-shared-dirs/%s = %d %s, want 404 NOT_FOUND", badID, rec.Code, rec.Body.String())
		}
	}
	listRec := rig.do(rig.session, http.MethodGet, "/api/v1/compute-container-shared-dirs", "")
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"items":[]`) {
		t.Fatalf("shared dirs were created by invalid PUT: %d %s", listRec.Code, listRec.Body.String())
	}
}

// H3 & M3: PATCH /nodes/{uuid}/runtime, POST /nodes/{uuid}/doctor (fallback),
// and POST /nodes/{uuid}/upgrade (fallback) return 404 NOT_FOUND (params.node)
// for nonexistent nodes without calling Online or CallNode.
func TestNodeCoreRoutesReturn404ForMissingNodeBeforeRPC(t *testing.T) {
	st, signer, token := monitorTestToken(t)
	if _, err := st.RegisterNode("offline-node", store.HashToken("tok"), "offline"); err != nil {
		t.Fatal(err)
	}
	var rpcCalls []string
	var onlineCalls []string
	router := Router(Deps{
		Store:      st,
		AuthSigner: signer,
		Online: func(uuid string) bool {
			onlineCalls = append(onlineCalls, uuid)
			return false
		},
		CallNode: func(_ context.Context, uuid, method string, _ any) (json.RawMessage, error) {
			rpcCalls = append(rpcCalls, uuid+":"+method)
			return nil, messages.NewProductError(messages.ErrorNodeOffline, "node offline: "+uuid, map[string]any{"node": uuid})
		},
	})
	send := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPatch, "/api/v1/nodes/missing-node/runtime", `{"runtime":"docker"}`},
		{http.MethodPost, "/api/v1/nodes/missing-node/doctor", ``},
		{http.MethodPost, "/api/v1/nodes/missing-node/upgrade", ``},
	} {
		rec := send(tc.method, tc.path, tc.body)
		code, _, params := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound || params["node"] != "missing-node" {
			t.Fatalf("%s %s = %d %s, want 404 NOT_FOUND params.node=missing-node", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if len(rpcCalls) != 0 || len(onlineCalls) != 0 {
		t.Fatalf("missing node invoked CallNode=%v Online=%v", rpcCalls, onlineCalls)
	}

	// Existing offline node keeps 409 NODE_OFFLINE.
	rec := send(http.MethodPatch, "/api/v1/nodes/offline-node/runtime", `{"runtime":"docker"}`)
	code, _, _ := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusConflict || code != messages.ErrorNodeOffline {
		t.Fatalf("existing offline node PATCH runtime = %d %s, want 409 NODE_OFFLINE", rec.Code, rec.Body.String())
	}
}

// H4 & M7: POST /updates/server rejects top-level JSON null with 400 and
// validates body before requireChannel/lockServerUpgrade; GET /updates/server/versions
// validates channel before requireChannel.
func TestServerUpgradeRejectsNullAndValidatesBeforeChannelOrLock(t *testing.T) {
	// 1. Live channel: null body must be rejected with 400 and not start an upgrade.
	c := newTestChannel(t)
	server := &upgradingServer{}
	run := newUpgradeRun(t, server, c)
	for _, body := range []string{"null", "  null  "} {
		rec := run.do(http.MethodPost, "/api/v1/updates/server", "application/json", body)
		code, _, _ := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusBadRequest || code != ErrorUpgradeSelectionInvalid {
			t.Fatalf("POST /updates/server %q = %d %s, want 400 %s", body, rec.Code, rec.Body.String(), ErrorUpgradeSelectionInvalid)
		}
	}

	// 2. No channel configured: invalid channel / invalid body returns 400 (not 409 UPDATE_NO_CHANNEL).
	noChan, _, _ := noChannelRun(t)
	rec := noChan.do(http.MethodGet, "/api/v1/updates/server/versions?channel=bogus", "", "")
	code, _, params := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusBadRequest || code != ErrorUpdateChannelInvalid || params["channel"] != "bogus" {
		t.Fatalf("no-channel invalid channel = %d %s, want 400 %s", rec.Code, rec.Body.String(), ErrorUpdateChannelInvalid)
	}
	rec = noChan.do(http.MethodPost, "/api/v1/updates/server", "application/json", `null`)
	code, _, _ = decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusBadRequest || code != ErrorUpgradeSelectionInvalid {
		t.Fatalf("no-channel null body = %d %s, want 400 %s", rec.Code, rec.Body.String(), ErrorUpgradeSelectionInvalid)
	}
}

// H5: cancelModelDownload and retryModelCache return 404 for id==0 or missing
// model/storage/node, and 409 when resources exist but ModelFileAt is missing.
func TestCancelDownloadAndCacheRetryDistinguishMissingResourceFromNoTask(t *testing.T) {
	r := newSaveToRig(t)
	// cancelModelDownload: id=0 and non-numeric return 404 NOT_FOUND (not 400).
	for _, badID := range []string{"0", "abc"} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
		req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": badID}))
		rec := httptest.NewRecorder()
		r.h.cancelModelDownload(rec, req)
		code, _, _ := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
			t.Fatalf("cancelModelDownload id=%q = %d %s, want 404 NOT_FOUND", badID, rec.Code, rec.Body.String())
		}
	}
	// cancelModelDownload: existing model + existing storage + no download row -> 409.
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(fmt.Sprintf(`{"storage_id":%d}`, r.nfs.ID)))
	req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID)}))
	rec := httptest.NewRecorder()
	r.h.cancelModelDownload(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancelModelDownload no active row = %d %s, want 409", rec.Code, rec.Body.String())
	}

	// retryModelCache: id=0 -> 404; existing model+storage+node with no file row -> 409 MODEL_CACHE_RETRY_BLOCKED.
	cacheStorage, err := r.st.CreateStorage(&store.Storage{
		Name: "h5-cache", Type: proto.StorageNFSCache, AllNodes: true, Enabled: true,
		Export: "fixture:/h5", Path: "/mnt/h5", CachePath: "/tmp/h5-cache",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, badID := range []string{"0", "abc"} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(fmt.Sprintf(`{"storage_id":%d}`, cacheStorage.ID)))
		req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": badID, "uuid": r.node.UUID}))
		rec := httptest.NewRecorder()
		r.h.retryModelCache(rec, req)
		code, _, _ := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
			t.Fatalf("retryModelCache id=%q = %d %s, want 404 NOT_FOUND", badID, rec.Code, rec.Body.String())
		}
	}
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(fmt.Sprintf(`{"storage_id":%d}`, cacheStorage.ID)))
	req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID), "uuid": r.node.UUID}))
	rec = httptest.NewRecorder()
	r.h.retryModelCache(rec, req)
	code, _, _ := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusConflict || code != ErrorModelCacheRetryBlocked {
		t.Fatalf("retryModelCache no cache row = %d %s, want 409 %s", rec.Code, rec.Body.String(), ErrorModelCacheRetryBlocked)
	}
}

// M1: Invalid non-empty query params are rejected with 400 across metrics,
// monitor/series, terminal/sessions, updates, images/sync, and inference templates.
func TestInvalidQueryParamsReturn400(t *testing.T) {
	// 1. /metrics/query: start, end, range, step
	mh := newMetricsQueryHandler(func(string, int64, int64, int64) ([]dto.MonitorSeries, error) {
		t.Fatal("MetricsQuery must not be called for invalid query params")
		return nil, nil
	})
	for _, tc := range []struct{ query, field string }{
		{"metric=m&range=bogus", "range"},
		{"metric=m&range=0s", "range"},
		{"metric=m&range=-1h", "range"},
		{"metric=m&step=bogus", "step"},
		{"metric=m&step=0s", "step"},
		{"metric=m&start=abc", "start"},
		{"metric=m&start=0", "start"},
		{"metric=m&start=-5", "start"},
		{"metric=m&end=abc", "end"},
		{"metric=m&end=-5", "end"},
	} {
		rec := httptest.NewRecorder()
		mh.metricsQuery(rec, httptest.NewRequest(http.MethodGet, "/api/v1/metrics/query?"+tc.query, nil))
		code, _, params := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusBadRequest || code != messages.ErrorFieldInvalid || params["field"] != tc.field {
			t.Fatalf("GET /metrics/query?%s = %d %s, want 400 FIELD_INVALID field=%s", tc.query, rec.Code, rec.Body.String(), tc.field)
		}
	}

	// 2. /monitor/series: step
	st, signer, token := monitorTestToken(t)
	monRouter := Router(Deps{Store: st, AuthSigner: signer, Monitor: &fakeMonitorService{}})
	for _, step := range []string{"fast", "0s", "-5s"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/monitor/series?metric=gpuworks_proxy_ttft_ms&step="+step, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		monRouter.ServeHTTP(rec, req)
		code, _, _ := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusBadRequest || code != ErrorMonitorRangeInvalid {
			t.Fatalf("GET /monitor/series step=%s = %d %s, want 400 %s", step, rec.Code, rec.Body.String(), ErrorMonitorRangeInvalid)
		}
	}

	// 3. /terminal/sessions: limit
	for _, limit := range []string{"abc", "0", "-1"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/terminal/sessions?limit="+limit, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		monRouter.ServeHTTP(rec, req)
		code, _, params := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusBadRequest || code != messages.ErrorFieldInvalid || params["field"] != "limit" {
			t.Fatalf("GET /terminal/sessions?limit=%s = %d %s, want 400 FIELD_INVALID field=limit", limit, rec.Code, rec.Body.String())
		}
	}

	// 4. /updates: cache_only, refresh; /images/sync: replace_uploaded BEFORE outbound channel fetch
	ch := newTestChannel(t)
	run := newUpgradeRun(t, &upgradingServer{}, ch)
	for _, tc := range []struct{ path, field string }{
		{"/api/v1/updates?cache_only=bogus", "cache_only"},
		{"/api/v1/updates?refresh=bogus", "refresh"},
	} {
		rec := run.do(http.MethodGet, tc.path, "", "")
		code, _, params := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusBadRequest || code != messages.ErrorFieldInvalid || params["field"] != tc.field {
			t.Fatalf("GET %s = %d %s, want 400 FIELD_INVALID field=%s", tc.path, rec.Code, rec.Body.String(), tc.field)
		}
	}
	beforeFetch := len(ch.requested())
	rec := run.do(http.MethodPost, "/api/v1/images/sync?replace_uploaded=bogus", "", "")
	code, _, params := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusBadRequest || code != messages.ErrorFieldInvalid || params["field"] != "replace_uploaded" {
		t.Fatalf("POST /images/sync?replace_uploaded=bogus = %d %s, want 400 FIELD_INVALID field=replace_uploaded", rec.Code, rec.Body.String())
	}
	if len(ch.requested()) != beforeFetch {
		t.Fatalf("invalid replace_uploaded triggered outbound channel fetch: %v", ch.requested())
	}

	// 5. /inference-templates/import & /evaluate: overwrite
	t.Run("inference_templates_overwrite", func(t *testing.T) {
		rig := newTokenRig(t)
		t.Cleanup(func() { _ = rig.st.Close() })
		for _, path := range []string{
			"/api/v1/inference-templates/import?overwrite=bogus",
			"/api/v1/inference-templates/evaluate?overwrite=bogus",
		} {
			rec := rig.do(rig.session, http.MethodPost, path, "models: []\n")
			code, _, params := decodeAPIErrorBody(t, rec)
			if rec.Code != http.StatusBadRequest || code != messages.ErrorFieldInvalid || params["field"] != "overwrite" {
				t.Fatalf("POST %s = %d %s, want 400 FIELD_INVALID field=overwrite", path, rec.Code, rec.Body.String())
			}
		}
	})
}

// M2: GET /nodes/{uuid}/terminal/settings returns 404 NOT_FOUND for unknown
// nodes while keeping 200 can_open=false for existing offline nodes.
func TestTerminalSettingsNotFoundVsOffline(t *testing.T) {
	st, signer, token := monitorTestToken(t)
	if _, err := st.RegisterNode("term-offline", store.HashToken("tok"), "term-offline"); err != nil {
		t.Fatal(err)
	}
	router := Router(Deps{
		Store:      st,
		AuthSigner: signer,
		Online:     func(string) bool { return false },
	})
	get := func(uuid string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+uuid+"/terminal/settings", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	rec := get("no-such-node")
	code, _, params := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound || params["node"] != "no-such-node" {
		t.Fatalf("unknown node terminal/settings = %d %s, want 404 NOT_FOUND params.node=no-such-node", rec.Code, rec.Body.String())
	}

	rec = get("term-offline")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"can_open":false`) {
		t.Fatalf("existing offline node terminal/settings = %d %s, want 200 can_open=false", rec.Code, rec.Body.String())
	}
}

// M4 & M5 (HTTP layer): quick-register rejects negative weight_bytes and
// context_length; POST /deployments rejects negative nnodes.
func TestQuickRegisterAndDeployRejectNegativeNumericFields(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })

	for _, tc := range []struct{ body, field string }{
		{`{"source":"huggingface","source_id":"org/neg-w","weight_bytes":-1}`, "weight_bytes"},
		{`{"source":"huggingface","source_id":"org/neg-c","context_length":-1}`, "context_length"},
	} {
		rec := rig.do(rig.session, http.MethodPost, "/api/v1/models/quick-register", tc.body)
		code, _, params := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusBadRequest || code != messages.ErrorFieldInvalid || params["field"] != tc.field {
			t.Fatalf("quick-register %s = %d %s, want 400 FIELD_INVALID field=%s", tc.body, rec.Code, rec.Body.String(), tc.field)
		}
	}

	rec := rig.do(rig.session, http.MethodPost, "/api/v1/deployments", `{"name":"neg-nn","engine":"vllm","nnodes":-1}`)
	code, _, params := decodeAPIErrorBody(t, rec)
	if rec.Code != http.StatusBadRequest || code != messages.ErrorFieldInvalid || params["field"] != "nnodes" {
		t.Fatalf("POST /deployments nnodes=-1 = %d %s, want 400 FIELD_INVALID field=nnodes", rec.Code, rec.Body.String())
	}

	evalRec := rig.do(rig.session, http.MethodPost, "/api/v1/evaluate", `{"engine":"vllm","nnodes":-1}`)
	if evalRec.Code != http.StatusOK {
		t.Fatalf("POST /evaluate nnodes=-1 = %d %s, want 200 evaluation with field error", evalRec.Code, evalRec.Body.String())
	}
	if !strings.Contains(evalRec.Body.String(), `"ok":false`) || !strings.Contains(evalRec.Body.String(), `"field":"nnodes"`) || !strings.Contains(evalRec.Body.String(), `"code":"FIELD_INVALID"`) {
		t.Fatalf("POST /evaluate nnodes=-1 body = %s, want ok=false with FIELD_INVALID on nnodes", evalRec.Body.String())
	}
}

// M6: downloadModel and copyModel return 404 NOT_FOUND for nonexistent
// explicit node_uuid/node_uuids, and copyModel checks modelID existence first.
func TestModelDownloadAndCopyReturn404ForMissingModelOrNode(t *testing.T) {
	r := newSaveToRig(t)
	r.nfsState(t, proto.StorageStateReady, true)
	r.h.d.ModelTransfers = stubNotFoundModelTransfers{}

	// downloadModel: nonexistent node with default storage (storage_id=0) and explicit local storage.
	for _, body := range []string{
		`{"node_uuid":"missing-node"}`,
		fmt.Sprintf(`{"storage_id":%d,"node_uuids":["missing-node"]}`, r.st.DefaultLocalStorageID()),
		fmt.Sprintf(`{"storage_id":%d,"node_uuid":"missing-node"}`, r.nfs.ID),
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID)}))
		rec := httptest.NewRecorder()
		r.h.downloadModel(rec, req)
		code, _, params := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound || params["node"] != "missing-node" {
			t.Fatalf("downloadModel %s = %d %s, want 404 NOT_FOUND params.node=missing-node", body, rec.Code, rec.Body.String())
		}
	}

	// copyModel: missing model checked first (even with missing storage_id in body).
	for _, badID := range []string{"0", "999999"} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"source":{},"target":{}}`))
		req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": badID}))
		rec := httptest.NewRecorder()
		r.h.copyModel(rec, req)
		code, _, _ := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
			t.Fatalf("copyModel model=%s = %d %s, want 404 NOT_FOUND", badID, rec.Code, rec.Body.String())
		}
	}

	// copyModel: nonexistent source/target node_uuid returns 404 NOT_FOUND (not 400).
	localID := r.st.DefaultLocalStorageID()
	for _, body := range []string{
		fmt.Sprintf(`{"source":{"storage_id":%d,"node_uuid":"missing-node"},"target":{"storage_id":%d}}`, localID, r.nfs.ID),
		fmt.Sprintf(`{"source":{"storage_id":%d},"target":{"storage_id":%d,"node_uuid":"missing-node"}}`, r.nfs.ID, localID),
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID)}))
		rec := httptest.NewRecorder()
		r.h.copyModel(rec, req)
		code, _, params := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound || params["node"] != "missing-node" {
			t.Fatalf("copyModel %s = %d %s, want 404 NOT_FOUND params.node=missing-node", body, rec.Code, rec.Body.String())
		}
	}
}

func TestDownloadModelValidatesAndTrimsNodeUUIDs(t *testing.T) {
	r := newSaveToRig(t)
	localID := r.st.DefaultLocalStorageID()
	for _, body := range []string{
		`{"node_uuids":[""]}`,
		fmt.Sprintf(`{"storage_id":%d,"node_uuids":["  "]}`, localID),
		fmt.Sprintf(`{"storage_id":%d,"node_uuids":[%q,""]}`, localID, r.node.UUID),
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID)}))
		rec := httptest.NewRecorder()
		r.h.downloadModel(rec, req)
		code, _, params := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusBadRequest || code != messages.ErrorFieldInvalid || params["field"] != "node_uuids" {
			t.Fatalf("downloadModel %s = %d %s, want 400 FIELD_INVALID field=node_uuids", body, rec.Code, rec.Body.String())
		}
	}

	// Whitespace around a valid node UUID is trimmed cleanly.
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(fmt.Sprintf(`{"node_uuids":[" %s "]}`, r.node.UUID)))
	req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID)}))
	rec := httptest.NewRecorder()
	r.h.downloadModel(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("downloadModel trimmed node_uuids = %d %s, want 202", rec.Code, rec.Body.String())
	}
}

// M8: GET /instances/{uuid}/events returns 404 for unknown UUID even when
// before > 0, while preserving 200 empty page past the end of a deleted
// instance's real timeline.
func TestInstanceEventsNotFoundWithBeforeCursor(t *testing.T) {
	st, signer, token := monitorTestToken(t)
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/m8", Revision: "main", Name: "m8"})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("m8-node", store.HashToken("tok"), "m8-node")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := createDeployment(st, &store.Deployment{TenantID: store.DefaultTenantID, Name: "m8-dep", ModelID: model.ID, Engine: "vllm", Image: "img:1", Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := st.CreateInstance(&store.Instance{UUID: "m8-inst", DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning})
	if err != nil {
		t.Fatal(err)
	}
	st.AddInstanceEventCode(inst, store.EventKindLifecycle, "CREATED", nil)

	router := Router(Deps{Store: st, AuthSigner: signer})
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Nonexistent UUID returns 404 both without and with before > 0.
	for _, path := range []string{
		"/api/v1/instances/no-such-inst/events",
		"/api/v1/instances/no-such-inst/events?before=10",
	} {
		rec := get(path)
		code, _, _ := decodeAPIErrorBody(t, rec)
		if rec.Code != http.StatusNotFound || code != messages.ErrorNotFound {
			t.Fatalf("GET %s = %d %s, want 404 NOT_FOUND", path, rec.Code, rec.Body.String())
		}
	}

	// Deleted instance with history still returns 200 empty page past cursor.
	if err := st.DeleteDeployment(dep.ID); err != nil {
		t.Fatal(err)
	}
	rec := get("/api/v1/instances/m8-inst/events?before=1")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Fatalf("deleted instance past-cursor page = %d %s, want 200 empty items", rec.Code, rec.Body.String())
	}
}

// L1: logsHistogram clamps positive out-of-range bucket values to 1s..24h
// instead of silently reverting them to 60000ms.
func TestLogsHistogramClampsOutOfRangePositiveBucket(t *testing.T) {
	var gotBucket int64
	h := &apiHandlers{d: Deps{
		LogsHistogram: func(_ context.Context, _ LogsFilter, bucketMS int64) (LogsBuckets, error) {
			gotBucket = bucketMS
			return LogsBuckets{List: dto.NewList([]LogsBucket{})}, nil
		},
	}}
	for _, tc := range []struct {
		raw  string
		want int64
	}{
		{"500", int64(time.Second / time.Millisecond)},
		{"1000", 1000},
		{"60000", 60000},
		{"999999999", int64(24 * time.Hour / time.Millisecond)},
	} {
		gotBucket = 0
		rec := httptest.NewRecorder()
		h.logsHistogram(rec, httptest.NewRequest(http.MethodGet, "/api/v1/logs/histogram?bucket="+tc.raw, nil))
		if rec.Code != http.StatusOK || gotBucket != tc.want {
			t.Fatalf("bucket=%s -> status=%d bucketMS=%d, want 200 bucketMS=%d", tc.raw, rec.Code, gotBucket, tc.want)
		}
	}
}
