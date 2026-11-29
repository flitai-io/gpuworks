package portal

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

type leaseRuntime struct {
	cubesandbox.Provider
	stops atomic.Int32
}

func (r *leaseRuntime) Observe(_ context.Context, scope cubesandbox.Scope, id string) (cubesandbox.Sandbox, error) {
	return cubesandbox.Sandbox{ID: id, OwnerID: scope.OwnerID, WorkspaceID: scope.WorkspaceID, AgentKind: "openclaw", StorageKind: store.StoragePVC, Known: true, Running: true}, nil
}
func (r *leaseRuntime) Persist(_ context.Context, _ cubesandbox.Scope, id string) (cubesandbox.PersistResult, error) {
	return cubesandbox.PersistResult{Confirmed: true, SandboxID: id}, nil
}
func (r *leaseRuntime) Stop(_ context.Context, _ cubesandbox.Scope, id string, saved cubesandbox.PersistResult) error {
	if !saved.Confirmed || saved.SandboxID != id {
		return errors.New("unconfirmed save")
	}
	r.stops.Add(1)
	return nil
}
func brokerFixture(t *testing.T) (*Broker, store.Workspace, *leaseRuntime) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	ctx := context.Background()
	if err = db.CreateUser(ctx, store.User{ID: "owner", Email: "lease@test", PasswordHash: []byte("hash")}); err != nil {
		t.Fatal(err)
	}
	workspace := store.Workspace{ID: "workspace", UserID: "owner", DeploymentID: "deployment", Model: store.ModelSnapshot{Model: "qwen3-8b", InstanceEpoch: "epoch"}}
	if err = db.CreateWorkspace(ctx, workspace); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveLease(ctx, store.Lease{WorkspaceID: workspace.ID, SandboxID: "sandbox", OperationID: "operation", State: "running", LastActive: time.Now().Add(-time.Hour).Unix(), BrokerGeneration: "generation", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	runtime := &leaseRuntime{}
	life := &app.Lifecycle{Store: db, Runtime: runtime, Idle: time.Second}
	return &Broker{Store: db, Life: life, Secret: []byte("secret"), HostToken: "host"}, workspace, runtime
}

type observedBody struct {
	io.ReadCloser
	once    sync.Once
	started chan struct{}
}

func (b *observedBody) Read(data []byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	return b.ReadCloser.Read(data)
}

func TestSlowBrokerBodyCannotDispatchAfterPauseRevokesCredential(t *testing.T) {
	broker, workspace, runtime := brokerFixture(t)
	var calls atomic.Int32
	broker.HostClient = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}
	token := broker.Token(workspace)
	started := make(chan struct{})
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = &observedBody{ReadCloser: r.Body, started: started}
		broker.ServeHTTP(w, r)
	}))
	reader, writer := io.Pipe()
	t.Cleanup(func() { writer.Close(); reader.Close(); public.CloseClientConnections(); public.Close() })
	request, err := http.NewRequest("POST", public.URL+"/v1/chat/completions", reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	result := make(chan int, 1)
	go func() {
		response, err := public.Client().Do(request)
		if err != nil {
			result <- 0
			return
		}
		defer response.Body.Close()
		io.Copy(io.Discard, response.Body)
		result <- response.StatusCode
	}()
	if _, err = writer.Write([]byte(`{"model":"q`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("body read was not observed")
	}
	if err = broker.Life.Reap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if runtime.stops.Load() != 1 {
		t.Fatal("fixture did not pause and revoke the idle generation")
	}
	if _, err = writer.Write([]byte(`wen","messages":[]}`)); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	select {
	case status := <-result:
		if status != 403 {
			t.Fatalf("revoked slow request returned %d", status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("slow request did not finish")
	}
	if calls.Load() != 0 {
		t.Fatal("request dispatched using a credential revoked during its body read")
	}
}

func TestBrokerStreamHoldsIdleReferenceUntilUpstreamCloses(t *testing.T) {
	broker, workspace, runtime := brokerFixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	target, _ := url.Parse(upstream.URL)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	broker.HostClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme = target.Scheme
		r.URL.Host = target.Host
		return transport.RoundTrip(r)
	})}
	finished := make(chan struct{})
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(finished); broker.ServeHTTP(w, r) }))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		public.CloseClientConnections()
		public.Close()
		upstream.Close()
		transport.CloseIdleConnections()
	})
	request, err := http.NewRequestWithContext(ctx, "POST", public.URL+"/v1/chat/completions", strings.NewReader(`{"messages":[],"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+broker.Token(workspace))
	response, err := public.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = response.Body.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if err = broker.Life.Reap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if runtime.stops.Load() != 0 {
		t.Fatal("idle collector paused an active broker stream")
	}
	cancel()
	response.Body.Close()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("broker reference did not release")
	}
	lease, err := broker.Store.Lease(context.Background(), workspace.ID)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(time.Unix(lease.LastActive, 0)) > 5*time.Second {
		t.Fatal("broker completion did not update activity deadline")
	}
	lease.LastActive = time.Now().Add(-time.Hour).Unix()
	if err = broker.Store.SaveLease(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	if err = broker.Life.Reap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if runtime.stops.Load() != 1 {
		t.Fatal("released broker reference still prevents idle collection")
	}
}
