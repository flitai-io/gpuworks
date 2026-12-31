package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestAppBootsFencedAndLiveActivatesWithoutRestart(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "gpuworks.db")
	st, err := store.OpenRuntimeWith(t.Context(), dbPath, bus.New(), store.OpenOptions{Backend: ServingBackend()})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateNodePending("gpu-01"); err != nil {
		st.Close()
		t.Fatal(err)
	}
	if err := st.SetStandbyFenceOffline(t.Context(), true, "shadow-cluster", "cluster-install"); err != nil {
		st.Close()
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = dir
	cfg.DBPath = dbPath
	cfg.AdminUser = "admin"
	cfg.AdminPassword = "password123"
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer a.Close()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
	})

	// Wait for HTTP listener to bind its ephemeral port.
	var addr string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if addr = a.Addr(); addr != "" && !strings.HasSuffix(addr, ":0") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if addr == "" || strings.HasSuffix(addr, ":0") {
		t.Fatalf("app did not bind ephemeral listener (addr=%q)", addr)
	}
	base := "http://" + addr

	// 1. /api/v1/readyz refuses while fenced.
	resp, err := http.Get(base + "/api/v1/readyz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), messages.ErrorClusterStandbyFenced) {
		t.Fatalf("fenced /api/v1/readyz = %d %s", resp.StatusCode, string(body))
	}

	// 2. Admin login succeeds while fenced.
	loginResp, err := http.Post(base+"/api/v1/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"password123"}`))
	if err != nil {
		t.Fatal(err)
	}
	loginBody, _ := io.ReadAll(loginResp.Body)
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("fenced login = %d %s", loginResp.StatusCode, string(loginBody))
	}
	var login struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(loginBody, &login); err != nil || login.Token == "" {
		t.Fatalf("login token parse: %s err=%v", string(loginBody), err)
	}

	authed := func(method, path, payload string) (*http.Response, string) {
		t.Helper()
		var r io.Reader
		if payload != "" {
			r = strings.NewReader(payload)
		}
		req, err := http.NewRequest(method, base+path, r)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+login.Token)
		if payload != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res, string(b)
	}

	// 3. Seeded node is visible and NOT flipped offline by stale_nodes while fenced.
	if res, b := authed(http.MethodGet, "/api/v1/nodes", ""); res.StatusCode != http.StatusOK || !strings.Contains(b, "gpu-01") {
		t.Fatalf("fenced GET /api/v1/nodes = %d %s", res.StatusCode, b)
	}
	// 4. Console manifest exposes locked standby banner.
	res, b := authed(http.MethodGet, "/api/v1/console/manifest", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("manifest = %d %s", res.StatusCode, b)
	}
	var manifest dto.ConsoleManifest
	if err := json.Unmarshal([]byte(b), &manifest); err != nil || manifest.Platform == nil || manifest.Platform.Message.Code != messages.ErrorClusterStandbyFenced {
		t.Fatalf("manifest.Platform = %+v (raw=%s err=%v)", manifest.Platform, b, err)
	}

	// 5. Activate live without restarting the server process.
	if res, b := authed(http.MethodPost, "/api/v1/cluster/standby/activate", ""); res.StatusCode != http.StatusOK {
		t.Fatalf("activate = %d %s", res.StatusCode, b)
	}

	// 6. /api/v1/readyz flips to 200 immediately on the same running server.
	resp2, err := http.Get(base + "/api/v1/readyz")
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("post-activate /api/v1/readyz = %d %s", resp2.StatusCode, string(body2))
	}
}

func TestFencedAppShutdownWritesNoMeteringWriters(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "gpuworks.db")
	st, err := store.OpenRuntimeWith(t.Context(), dbPath, bus.New(), store.OpenOptions{Backend: ServingBackend()})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetStandbyFenceOffline(t.Context(), true, "shadow-cluster", "cluster-install"); err != nil {
		st.Close()
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = dir
	cfg.DBPath = dbPath
	cfg.AdminUser = "admin"
	cfg.AdminPassword = "password123"
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if addr := a.Addr(); addr != "" && !strings.HasSuffix(addr, ":0") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	// Shut down and close WITHOUT ever activating standby.
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("fenced App.Run exited with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("fenced App.Run did not stop within 10s")
	}
	if err := a.Close(); err != nil {
		t.Fatalf("fenced App.Close: %v", err)
	}

	checkSt, err := store.OpenRuntimeWith(t.Context(), dbPath, bus.New(), store.OpenOptions{Backend: ServingBackend()})
	if err != nil {
		t.Fatal(err)
	}
	defer checkSt.Close()
	writers, err := checkSt.MeteringWriters(t.Context())
	if err != nil {
		t.Fatalf("MeteringWriters: %v", err)
	}
	if len(writers) != 0 {
		t.Fatalf("fenced shutdown wrote %d phantom metering_writers rows: %+v", len(writers), writers)
	}
}
