package portal

import (
	"context"
	"encoding/json"
	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/artifact"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/openclaw"
	"gpuworks.ai/cloud-agent/internal/store"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type backgroundRuntime struct {
	cubesandbox.Provider
	gateway string
}

func (b *backgroundRuntime) Observe(_ context.Context, scope cubesandbox.Scope, id string) (cubesandbox.Sandbox, error) {
	return cubesandbox.Sandbox{ID: id, OwnerID: scope.OwnerID, WorkspaceID: scope.WorkspaceID, AgentKind: "openclaw", StorageKind: store.StoragePVC, Known: true, Running: true, GatewayURL: b.gateway, GatewayToken: "gateway-token"}, nil
}
func (b *backgroundRuntime) Files(context.Context, cubesandbox.Scope, string, string) ([]cubesandbox.File, error) {
	return []cubesandbox.File{}, nil
}
func TestBrowserDisconnectDoesNotCancelDurableTask(t *testing.T) {
	ctx := context.Background()
	db, e := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.DB.Close() })
	if e = db.EnsureRecoverySchema(ctx); e != nil {
		t.Fatal(e)
	}
	if e = db.CreateUser(ctx, store.User{ID: "owner", Email: "background@test", PasswordHash: []byte("hash")}); e != nil {
		t.Fatal(e)
	}
	if e = db.CreateWorkspace(ctx, store.Workspace{ID: "workspace", UserID: "owner", DeploymentID: "deployment", Model: store.ModelSnapshot{Model: "qwen3-8b", InstanceEpoch: "epoch", ContextWindow: 16384, MaxOutputTokens: 4096}}); e != nil {
		t.Fatal(e)
	}
	if e = db.NewSession(ctx, auth.Hash("cookie"), "owner", time.Now().Add(time.Hour).Unix()); e != nil {
		t.Fatal(e)
	}
	if e = db.SaveLease(ctx, store.Lease{WorkspaceID: "workspace", SandboxID: "sandbox", OperationID: "operation", State: "running", BrokerGeneration: "generation", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}); e != nil {
		t.Fatal(e)
	}
	proceed := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(proceed) }) }
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wire struct {
			MaxOutputTokens int `json:"max_output_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			t.Error(err)
		}
		if wire.MaxOutputTokens != 2048 {
			t.Errorf("actual production handler sent output budget %d", wire.MaxOutputTokens)
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "Bearer gateway-token" {
			t.Error("Gateway authorization boundary violated")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_fixture\",\"status\":\"in_progress\"}}\n\n")
		w.(http.Flusher).Flush()
		<-proceed
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"background-complete\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_fixture\",\"status\":\"completed\"}}\n\n")
	}))
	captured := make(chan context.Context, 1)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) { captured <- r.Context(); return transport.RoundTrip(r) })}
	runtime := &backgroundRuntime{gateway: gateway.URL}
	service := &Server{Store: db, Auth: &auth.Service{Store: db}, Life: &app.Lifecycle{Store: db, Runtime: runtime, Idle: time.Hour}, Gateway: &openclaw.Client{HTTP: client}, Archives: &artifact.Manager{Root: t.TempDir()}}
	runner, e := service.StartRunner(ctx)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { release(); _ = runner.Stop(context.Background()) })
	incomingCancelled := make(chan struct{})
	handlerFinished := make(chan struct{})
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		go func() { <-r.Context().Done(); close(incomingCancelled) }()
		service.Handler().ServeHTTP(w, r)
		close(handlerFinished)
	}))
	t.Cleanup(func() { release(); public.Close(); gateway.Close(); transport.CloseIdleConnections() })
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	request, e := http.NewRequestWithContext(requestCtx, "POST", public.URL+"/api/v1/workspaces/workspace/chat", strings.NewReader(`{"message":"background task"}`))
	if e != nil {
		t.Fatal(e)
	}
	request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "cookie"})
	response, e := public.Client().Do(request)
	if e != nil {
		t.Fatal(e)
	}
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
	if _, e = response.Body.Read(make([]byte, 1)); e != nil {
		t.Fatal(e)
	}
	var taskCtx context.Context
	select {
	case taskCtx = <-captured:
	case <-time.After(20 * time.Second):
		t.Fatal("durable worker never reached the owned native Gateway; inspect task preparation failure")
	}
	cancel()
	response.Body.Close()
	select {
	case <-incomingCancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture did not disconnect browser request")
	}
	if e = taskCtx.Err(); e != nil {
		t.Fatal("browser disconnect propagated to durable agent task")
	}
	select {
	case <-handlerFinished:
	case <-time.After(10 * time.Second):
		t.Fatal("observer did not detach from the running task")
	}
	release()
	deadline := time.Now().Add(10 * time.Second)
	for {
		tasks, err := db.Tasks(ctx, "workspace")
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) == 1 && tasks[0].State == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not complete detached task")
		}
		time.Sleep(10 * time.Millisecond)
	}
	tasks, e := db.Tasks(ctx, "workspace")
	if e != nil || len(tasks) != 1 || tasks[0].State != "completed" || tasks[0].ArchiveState != "complete" {
		t.Fatalf("detached task not completed: %+v %v", tasks, e)
	}
	messages, e := db.Messages(ctx, "workspace")
	if e != nil || len(messages) != 2 || messages[1].Content != "background-complete" {
		t.Fatal("background assistant result was not persisted")
	}
}
