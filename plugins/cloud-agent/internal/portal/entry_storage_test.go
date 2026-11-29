package portal

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/store"
)

func TestHermesDefaultEntryLeavesLegacyPVCAndPreparesNewRootfs(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	u := store.User{ID: "owner", Email: "entry-storage@test", PasswordHash: []byte("hash")}
	if err = db.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateWorkspace(ctx, store.Workspace{ID: "legacy", UserID: u.ID, AgentKind: "hermes", StorageKind: store.StoragePVC, DeploymentID: "model", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveLease(ctx, store.Lease{WorkspaceID: "legacy", SandboxID: "old-pvc-sandbox", OperationID: "old-op", State: "stopped"}); err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: db, DefaultAgent: "hermes", HermesSmallContext: true, Host: &app.Host{Client: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" {
			t.Error("unexpected Host request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"models":[{"deployment_id":"model","model":"bound","ready":true,"context_window":16384,"max_output_tokens":2048}]}`)), Header: make(http.Header)}, nil
	})}}}
	var selected string
	for range 2 {
		r := httptest.NewRequest("POST", "/api/v1/entry?prepare=1", nil)
		w := httptest.NewRecorder()
		s.entry(w, r, u)
		var out struct {
			Workspace store.Workspace `json:"workspace"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Workspace.StorageKind != store.StorageRootfsPause || out.Workspace.ID == "legacy" {
			t.Fatal("default entry reused old PVC", w.Code, w.Body.String())
		}
		if selected != "" && selected != out.Workspace.ID {
			t.Fatal("entry duplicated new rootfs workspace")
		}
		selected = out.Workspace.ID
	}
	legacy, err := db.WorkspaceByID(ctx, "legacy")
	if err != nil || legacy.StorageKind != store.StoragePVC {
		t.Fatal("legacy PVC identity was migrated", err)
	}
	lease, err := db.Lease(ctx, "legacy")
	if err != nil || lease.SandboxID != "old-pvc-sandbox" || lease.OperationID != "old-op" || lease.State != "stopped" {
		t.Fatal("old PVC lease was modified", err)
	}
	all, err := db.Workspaces(ctx, u.ID)
	if err != nil || len(all) != 2 {
		t.Fatal("legacy workspace disappeared from history", err)
	}
}

func TestCreateWorkspaceRevalidatesSelectedReplicaAndEpoch(t *testing.T) {
	ctx := context.Background()
	s, public := portalUploadFixture(t, ctx)
	s.DefaultAgent = "hermes"
	s.HermesSmallContext = true
	s.Host = &app.Host{Client: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"models":[
			{"deployment_id":"7","id":"8k","instance_epoch":"small","model":"shared","ready":true,"context_window":8192,"max_output_tokens":2048},
			{"deployment_id":"7","id":"16k","instance_epoch":"selected","model":"shared","ready":true,"context_window":16384,"max_output_tokens":2048}
		]}`))}, nil
	})}}
	base := public.URL + "/api/v1/workspaces"
	status, catalog, _ := attachmentRequest(t, public.Client(), http.MethodGet, public.URL+"/api/v1/models", "owner", nil)
	var out struct{ Models []store.ModelSnapshot }
	if status != http.StatusOK || json.Unmarshal(catalog, &out) != nil || len(out.Models) != 2 || out.Models[0].Ready || !out.Models[1].Ready {
		t.Fatalf("model catalog = %d %s", status, catalog)
	}
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"deployment_id":"7","instance_id":"16k","instance_epoch":"stale"}`, http.StatusConflict},
		{`{"deployment_id":"7","instance_id":"8k","instance_epoch":"small"}`, http.StatusConflict},
		{`{"deployment_id":"7","instance_id":"16k"}`, http.StatusBadRequest},
		{`{"deployment_id":"7","instance_id":"16k","instance_epoch":"selected"}`, http.StatusCreated},
		{`{"deployment_id":"7"}`, http.StatusCreated},
	} {
		req, err := http.NewRequest(http.MethodPost, base, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "owner-cookie"})
		req.Header.Set("Content-Type", "application/json")
		resp, err := public.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != tc.want {
			t.Fatalf("create %s = %d %s (%v)", tc.body, resp.StatusCode, body, err)
		}
		if tc.want == http.StatusCreated {
			var ws store.Workspace
			if err := json.Unmarshal(body, &ws); err != nil {
				t.Fatal(err)
			}
			saved, err := s.Store.WorkspaceByID(ctx, ws.ID)
			if err != nil || saved.Model.ID != "16k" || saved.Model.InstanceEpoch != "selected" || saved.Model.DeploymentID != "7" {
				t.Fatalf("saved model = %+v (%v)", saved.Model, err)
			}
		}
	}
	workspaces, err := s.Store.Workspaces(ctx, "owner")
	if err != nil || len(workspaces) != 4 {
		t.Fatalf("workspace count = %d (%v)", len(workspaces), err)
	}
}
