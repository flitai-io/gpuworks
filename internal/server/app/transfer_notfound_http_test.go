package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/controller"
	"gpuworks.ai/gpuworks/internal/server/hub"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/transferwire"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// GWKS-1251 end-to-end HTTP test using the real production wiring
// (api.Router -> transferwire.Adapter -> imagetransfer.Service / controller.ModelTransfers -> store).
func TestImageAndModelTransferRoutesReturn404NamingMissingObjects(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "gwks_1251_e2e"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", "gpuworks-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	user, err := st.AuthenticateUser("admin", "gpuworks-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewTokenSigner(filepath.Join(t.TempDir(), "auth-secret"), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, session, err := st.CreateManagementSession(context.Background(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), user, time.Hour, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, err := signer.Sign(auth.Claims{UserID: user.ID, Username: user.Username, Role: user.Role, SessionID: session.TokenHash})
	if err != nil {
		t.Fatal(err)
	}

	img, err := st.UpsertImage(&store.Image{ImageRef: "repo/img:v1", Engine: "vllm", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/m", Revision: "main", Name: "m"})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("existing-node", store.HashToken("tok"), "existing-node")
	if err != nil {
		t.Fatal(err)
	}

	networks := network.New(st, network.StoreCatalog{Store: st})
	h := hub.New(st, slog.Default())
	imgTransfer := transferwire.NewAdapter(transferwire.Config[*store.ImageNode]{
		Hub:         h,
		Repo:        st.ImageTransferRepo(),
		Networks:    networks,
		Planner:     planning.NewPullPlanner(st, networks),
		MapRow:      store.ImageNodeFromTransfer,
		NotFoundErr: store.ErrNotFound,
		Logger:      slog.Default(),
	})
	ctrl := controller.New(st, imgTransfer.ControllerHub(h), slog.Default())

	router := api.Router(api.Deps{
		Store:          st,
		AuthSigner:     signer,
		Online:         h.Online,
		ModelTransfers: ctrl.Transfers().WithAPI(st, networks),
		PeerSync: api.PeerSyncHooks{
			SyncImageWithRate: imgTransfer.SyncImageFromRateForRequest,
			ProbeImage:        imgTransfer.ProbeImagePath,
			ProbeImageResult:  imgTransfer.ProbeImagePathResult,
			RetryImage:        imgTransfer.RetryImageSyncForRequest,
		},
		ImageFetch: api.ImageFetchHooks{
			Pull:   imgTransfer.PullImageForRequest,
			Cancel: imgTransfer.CancelImageTransfer,
			Remove: imgTransfer.RemoveImageFromNode,
		},
		InspectImage: imgTransfer.InspectImage,
	})

	send := func(method, path, body string) (int, string, string, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var out struct {
			Code   string         `json:"code"`
			Error  string         `json:"error"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: decode %q: %v", method, path, rec.Body.String(), err)
		}
		return rec.Code, out.Code, out.Error, out.Params
	}

	cases := []struct {
		name     string
		method   string
		path     string
		body     string
		paramKey string
		wantVal  any
	}{
		{"image sync missing image", http.MethodPost, "/api/v1/images/999999/nodes/nope/sync", `{}`, "image_id", float64(999999)},
		{"image sync missing node", http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/nope/sync", img.ID), `{}`, "node", "nope"},
		{"image peer sync missing node", http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/nope/sync", img.ID), `{"source_node":"existing-node"}`, "node", "nope"},
		{"image peer sync missing source node", http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/%s/sync", img.ID, node.UUID), `{"source_node":"nope-src"}`, "node", "nope-src"},
		{"image sync url missing image", http.MethodPost, fmt.Sprintf("/api/v1/images/999999/nodes/%s/sync", node.UUID), `{"source":"url","archive_url":"https://archive.example/img.tar"}`, "image_id", float64(999999)},
		{"image sync probe missing image", http.MethodPost, "/api/v1/images/999999/nodes/nope/sync/probe", `{"source_node":"existing-node"}`, "image_id", float64(999999)},
		{"image sync probe missing target", http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/nope/sync/probe", img.ID), `{"source_node":"existing-node"}`, "node", "nope"},
		{"image sync retry missing node", http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/nope/sync/retry", img.ID), `{}`, "node", "nope"},
		{"image sync retry missing source node", http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/%s/sync/retry", img.ID, node.UUID), `{"source_node":"nope-src"}`, "node", "nope-src"},
		{"image sync retry url missing image", http.MethodPost, fmt.Sprintf("/api/v1/images/999999/nodes/%s/sync/retry", node.UUID), `{"source":"url","archive_url":"https://archive.example/img.tar"}`, "image_id", float64(999999)},
		{"image cancel missing image", http.MethodPost, "/api/v1/images/999999/nodes/nope/cancel", `{}`, "image_id", float64(999999)},
		{"image cancel missing node", http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/nope/cancel", img.ID), `{}`, "node", "nope"},
		{"image inspect missing image", http.MethodPost, "/api/v1/images/999999/nodes/nope/inspect", `{}`, "image_id", float64(999999)},
		{"image inspect missing node", http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/nope/inspect", img.ID), `{}`, "node", "nope"},
		{"image remove missing image", http.MethodDelete, "/api/v1/images/999999/nodes/nope", ``, "image_id", float64(999999)},
		{"image remove missing node", http.MethodDelete, fmt.Sprintf("/api/v1/images/%d/nodes/nope", img.ID), ``, "node", "nope"},
		{"model sync missing model", http.MethodPost, "/api/v1/models/999999/nodes/nope/sync", `{}`, "model_id", float64(999999)},
		{"model sync missing node", http.MethodPost, fmt.Sprintf("/api/v1/models/%d/nodes/nope/sync", model.ID), `{}`, "node", "nope"},
		{"model sync missing source node", http.MethodPost, fmt.Sprintf("/api/v1/models/%d/nodes/%s/sync", model.ID, node.UUID), `{"source_node":"nope-src"}`, "node", "nope-src"},
		{"model sync probe missing model", http.MethodPost, "/api/v1/models/999999/nodes/nope/sync/probe", `{"source_node":"existing-node"}`, "model_id", float64(999999)},
		{"model sync probe missing node", http.MethodPost, fmt.Sprintf("/api/v1/models/%d/nodes/nope/sync/probe", model.ID), `{"source_node":"existing-node"}`, "node", "nope"},
		{"model sync cancel missing model", http.MethodPost, fmt.Sprintf("/api/v1/models/999999/nodes/%s/sync/cancel", node.UUID), `{}`, "model_id", float64(999999)},
		{"model sync cancel missing node", http.MethodPost, fmt.Sprintf("/api/v1/models/%d/nodes/nope/sync/cancel", model.ID), `{}`, "node", "nope"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, code, msg, params := send(tc.method, tc.path, tc.body)
			if status != http.StatusNotFound || code != messages.ErrorNotFound || params[tc.paramKey] != tc.wantVal {
				t.Fatalf("%s %s = %d code=%q msg=%q params=%v, want 404 %s %s=%v",
					tc.method, tc.path, status, code, msg, params, messages.ErrorNotFound, tc.paramKey, tc.wantVal)
			}
		})
	}

	// Existing image/model + existing offline node still returns 409 CONFLICT (not 404).
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/%s/sync", img.ID, node.UUID), `{}`},
		{http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/%s/cancel", img.ID, node.UUID), `{}`},
		{http.MethodPost, fmt.Sprintf("/api/v1/images/%d/nodes/%s/inspect", img.ID, node.UUID), `{}`},
		{http.MethodDelete, fmt.Sprintf("/api/v1/images/%d/nodes/%s", img.ID, node.UUID), ``},
		{http.MethodPost, fmt.Sprintf("/api/v1/models/%d/nodes/%s/sync", model.ID, node.UUID), `{}`},
		{http.MethodPost, fmt.Sprintf("/api/v1/models/%d/nodes/%s/sync/cancel", model.ID, node.UUID), `{}`},
	} {
		status, code, msg, _ := send(tc.method, tc.path, tc.body)
		if status != http.StatusConflict {
			t.Errorf("existing object conflict %s %s = %d code=%q msg=%q, want 409", tc.method, tc.path, status, code, msg)
		}
	}
}
