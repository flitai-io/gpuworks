package portal

import (
	"context"
	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/store"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrokerPinsEpochAndRevokesStoppedLease(t *testing.T) {
	db, e := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.DB.Close()
	ctx := context.Background()
	if e = db.CreateUser(ctx, store.User{ID: "owner", Email: "o@test", PasswordHash: []byte("h")}); e != nil {
		t.Fatal(e)
	}
	ws := store.Workspace{ID: "workspace", UserID: "owner", DeploymentID: "deployment", Model: store.ModelSnapshot{Model: "Qwen/Qwen3-8B", InstanceEpoch: "epoch-1"}}
	if e = db.CreateWorkspace(ctx, ws); e != nil {
		t.Fatal(e)
	}
	lease := store.Lease{WorkspaceID: ws.ID, SandboxID: "sandbox", OperationID: "operation", State: "running", BrokerGeneration: "generation-1", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}
	if e = db.SaveLease(ctx, lease); e != nil {
		t.Fatal(e)
	}
	calls := 0
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/v1/deployments/deployment/chat/completions" {
			t.Error(r.URL.Path)
		}
		if r.Header.Get("X-Gpuworks-Instance-Epoch") != "epoch-1" {
			t.Fatal("epoch missing")
		}
		data, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(data), `"model":"Qwen/Qwen3-8B"`) {
			t.Fatalf("served model not pinned: %s", data)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})}
	b := &Broker{Life: &app.Lifecycle{Store: db}, Store: db, HostClient: client, HostToken: "host-secret", Secret: []byte("broker-secret")}
	token := b.Token(ws)
	request := func() int {
		r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"attacker","messages":[]}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		return w.Code
	}
	if code := request(); code != 200 {
		t.Fatal(code)
	}
	nullRequest := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader("null"))
	nullRequest.Header.Set("Authorization", "Bearer "+token)
	nullResponse := httptest.NewRecorder()
	b.ServeHTTP(nullResponse, nullRequest)
	if nullResponse.Code != 400 {
		t.Fatal("null inference request was not rejected")
	}
	lease.State = "stopped"
	lease.BrokerGeneration = ""
	if e = db.SaveLease(ctx, lease); e != nil {
		t.Fatal(e)
	}
	if code := request(); code == 200 {
		t.Fatal("stopped sandbox token remained valid")
	}
	if calls != 1 {
		t.Fatalf("forwarded %d requests", calls)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBrokerStreamsAndPropagatesUserCancellation(t *testing.T) {
	db, e := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.DB.Close()
	ctx := context.Background()
	if e = db.CreateUser(ctx, store.User{ID: "owner", Email: "stream@test", PasswordHash: []byte("hash")}); e != nil {
		t.Fatal(e)
	}
	ws := store.Workspace{ID: "workspace", UserID: "owner", DeploymentID: "deployment", Model: store.ModelSnapshot{Model: "Qwen/Qwen3-8B", InstanceEpoch: "epoch"}}
	if e = db.CreateWorkspace(ctx, ws); e != nil {
		t.Fatal(e)
	}
	if e = db.SaveLease(ctx, store.Lease{WorkspaceID: ws.ID, SandboxID: "sandbox", OperationID: "operation", State: "running", BrokerGeneration: "generation", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}); e != nil {
		t.Fatal(e)
	}
	cancelled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(cancelled)
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 30 * time.Minute, Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme = target.Scheme
		r.URL.Host = target.Host
		return transport.RoundTrip(r)
	})}
	broker := &Broker{Life: &app.Lifecycle{Store: db}, Store: db, HostClient: client, HostToken: "host", Secret: []byte("secret")}
	public := httptest.NewServer(broker)
	defer public.Close()
	requestCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, e := http.NewRequestWithContext(requestCtx, "POST", public.URL+"/v1/chat/completions", strings.NewReader(`{"messages":[],"stream":true}`))
	if e != nil {
		t.Fatal(e)
	}
	request.Header.Set("Authorization", "Bearer "+broker.Token(ws))
	response, e := public.Client().Do(request)
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	chunk := make([]byte, len("data: first\n\n"))
	if _, e = io.ReadFull(response.Body, chunk); e != nil {
		t.Fatal(e)
	}
	if string(chunk) != "data: first\n\n" {
		t.Fatal("SSE did not stream before completion")
	}
	cancel()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("user cancellation did not reach host inference request")
	}
}
