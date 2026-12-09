package main

import (
	"context"
	"encoding/json"
	"errors"
	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/portal"
	"gpuworks.ai/cloud-agent/internal/store"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUnconfiguredPluginIsHealthyAndRejectsInvalidConfig(t *testing.T) {
	m := &manager{state: t.TempDir(), host: &app.Host{Token: "host-token"}}
	h := m.admin()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	var health struct {
		Ready         bool   `json:"ready"`
		SetupRequired bool   `json:"setup_required"`
		Protocol      string `json:"protocol"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &health); e != nil {
		t.Fatal(e)
	}
	if !health.Ready || !health.SetupRequired || health.Protocol != "gpuworks.plugin/v1" {
		t.Fatalf("wrong readiness: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("PUT", "/v1/admin/config", strings.NewReader(`{"broker_base_url":"file:///etc/passwd","idle_seconds":900}`)))
	if w.Code != 409 {
		t.Fatalf("invalid config accepted: %d %s", w.Code, w.Body.String())
	}
	if m.active.Load() != nil {
		t.Fatal("invalid config activated runtime")
	}
	w = httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 503 || !strings.Contains(w.Body.String(), "等待管理员") {
		t.Fatal("missing setup page")
	}
}
func TestConfigReadNeverExposesAPIKey(t *testing.T) {
	m := &manager{}
	m.cfg.Cube.APIKey = "secret-cube-key"
	w := httptest.NewRecorder()
	m.admin().ServeHTTP(w, httptest.NewRequest("GET", "/v1/admin/config", nil))
	if strings.Contains(w.Body.String(), "secret-cube-key") {
		t.Fatal("configuration leaked Cube key")
	}
	if m.cfg.Cube.APIKey != "secret-cube-key" {
		t.Fatal("redaction modified stored configuration")
	}
}

func TestOriginMustBeCanonicalOrigin(t *testing.T) {
	for _, raw := range []string{"https://portal.example/path", "https://portal.example/", "https://portal.example?q=x", "https://user:pass@portal.example", "https://portal.example:443", "javascript:alert(1)"} {
		if validOrigin(raw) {
			t.Fatalf("invalid origin accepted: %s", raw)
		}
	}
	for _, raw := range []string{"http://127.0.0.1:28842", "https://portal.example"} {
		if !validOrigin(raw) {
			t.Fatalf("valid origin rejected: %s", raw)
		}
	}
}

type blockedTransport struct{ started chan struct{} }

func (b blockedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	close(b.started)
	<-r.Context().Done()
	return nil, r.Context().Err()
}
func TestPolicyUpdateDoesNotWaitForNetworkRequest(t *testing.T) {
	db, e := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.DB.Close()
	ctx := context.Background()
	if e = db.CreateUser(ctx, store.User{ID: "u", Email: "hot@test", PasswordHash: []byte("hash")}); e != nil {
		t.Fatal(e)
	}
	if e = db.NewSession(ctx, auth.Hash("cookie"), "u", time.Now().Add(time.Hour).Unix()); e != nil {
		t.Fatal(e)
	}
	cfg := config{NodeID: "node", NodeName: "node", BrokerBaseURL: "http://broker", IdleSeconds: 60, CapacityCPU: 2, CapacityMemoryMiB: 2048}
	cfg.Cube.APIURL = "http://cube"
	cfg.Cube.TemplateID = "template"
	started := make(chan struct{})
	host := &app.Host{Client: &http.Client{Transport: blockedTransport{started: started}}}
	life := &app.Lifecycle{}
	m := &manager{cfg: cfg, db: db}
	m.active.Store(&activeService{service: &portal.Server{Store: db, Auth: &auth.Service{Store: db}, Host: host, Life: life}})
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	request := httptest.NewRequest("GET", "/api/v1/models", nil).WithContext(requestCtx)
	request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "cookie"})
	finished := make(chan struct{})
	go func() { m.ServeHTTP(httptest.NewRecorder(), request); close(finished) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not reach network fixture")
	}
	cfg.IdleSeconds = 120
	updated := make(chan error, 1)
	go func() { updated <- m.activate(context.Background(), cfg, false) }()
	select {
	case e := <-updated:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("config policy waited for a network stream")
	}
	cancel()
	<-finished
	if life.IdleDuration() != 2*time.Minute {
		t.Fatal("live policy not updated")
	}
	if m.active.Load().service.Life != life {
		t.Fatal("configuration replaced lifecycle task ownership")
	}
}
func TestCancelledConfigurationCannotCommit(t *testing.T) {
	m := &manager{state: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := m.saveConfig(ctx, config{}); !errors.Is(e, context.Canceled) {
		t.Fatal("cancelled configuration was saved")
	}
}
