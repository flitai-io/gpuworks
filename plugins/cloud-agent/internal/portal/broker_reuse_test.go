package portal

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

type retainedBrokerRuntime struct{ leaseRuntime }

func (r *retainedBrokerRuntime) Observe(_ context.Context, s cubesandbox.Scope, id string) (cubesandbox.Sandbox, error) {
	return cubesandbox.Sandbox{ID: id, OwnerID: s.OwnerID, WorkspaceID: s.WorkspaceID, OperationID: "operation", AgentKind: "hermes", StorageKind: store.StorageRootfsPause, Known: true, Running: true}, nil
}

func TestHermesRetainedBrokerCredentialStillRejectsStoppedDisabledAndExpired(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	if err = db.CreateUser(ctx, store.User{ID: "owner", Email: "retained@test", PasswordHash: []byte("hash")}); err != nil {
		t.Fatal(err)
	}
	ws := store.Workspace{ID: "workspace", UserID: "owner", AgentKind: "hermes", StorageKind: store.StorageRootfsPause, DeploymentID: "deployment", Model: store.ModelSnapshot{Model: "bound", InstanceEpoch: "epoch", ContextWindow: 16384, MaxOutputTokens: 2048}}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	original := store.Lease{WorkspaceID: ws.ID, SandboxID: "sandbox", OperationID: "operation", State: "running", LastActive: time.Now().Add(-time.Hour).Unix(), BrokerGeneration: "retained-generation", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}
	if err = db.SaveLease(ctx, original); err != nil {
		t.Fatal(err)
	}
	life := &app.Lifecycle{Store: db, Runtime: &retainedBrokerRuntime{}, Idle: time.Second}
	var calls atomic.Int32
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer current-host-token" || r.Header.Get("X-Gpuworks-Instance-Epoch") != "epoch" {
			t.Error("retained Gateway bypassed current broker Host identity")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})}
	// A new Broker instance represents a restarted plugin with the current
	// Host token. Native credentials contain only the stable workspace HMAC.
	broker := &Broker{Store: db, Life: life, Secret: []byte("persistent-workspace-key"), HostToken: "current-host-token", HostClient: client}
	previous := &Broker{Store: db, Secret: []byte("persistent-workspace-key"), HostToken: "previous-host-token"}
	token := previous.Token(ws)
	public := httptest.NewServer(broker)
	defer public.Close()
	request := func() int {
		r, err := http.NewRequest("POST", public.URL+"/v1/chat/completions", strings.NewReader(`{"messages":[],"max_tokens":10}`))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		response, err := public.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		io.Copy(io.Discard, response.Body)
		return response.StatusCode
	}
	if err = life.Reap(ctx); err != nil {
		t.Fatal(err)
	}
	paused, err := db.Lease(ctx, ws.ID)
	if err != nil || paused.State != "stopped" || paused.BrokerGeneration != original.BrokerGeneration || paused.BrokerExpiresAt != original.BrokerExpiresAt {
		t.Fatal("fixture did not retain paused generation", err)
	}
	if status := request(); status != 403 || calls.Load() != 0 {
		t.Fatal("stopped credential reached Host", status)
	}
	for _, state := range []string{"unknown", "starting", "configuring"} {
		paused.State = state
		if err = db.SaveLease(ctx, paused); err != nil {
			t.Fatal(err)
		}
		if status := request(); status != 403 || calls.Load() != 0 {
			t.Fatal("nonrunning credential reached Host", state, status)
		}
	}
	paused.State = "running"
	if err = db.SaveLease(ctx, paused); err != nil {
		t.Fatal(err)
	}
	if broker.Token(ws) != token || request() != 200 || calls.Load() != 1 {
		t.Fatal("same active scoped credential did not use current broker")
	}
	paused.BrokerExpiresAt = time.Now().Add(-time.Second).Unix()
	if err = db.SaveLease(ctx, paused); err != nil {
		t.Fatal(err)
	}
	if status := request(); status != 403 || calls.Load() != 1 {
		t.Fatal("expired credential reached Host", status)
	}
	paused.BrokerExpiresAt = original.BrokerExpiresAt
	if err = db.SaveLease(ctx, paused); err != nil {
		t.Fatal(err)
	}
	if err = db.Disable(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if status := request(); status != 403 || calls.Load() != 1 {
		t.Fatal("disabled account reached Host", status)
	}
}
