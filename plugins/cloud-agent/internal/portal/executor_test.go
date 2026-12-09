package portal

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/harness"
	"gpuworks.ai/cloud-agent/internal/openclaw"
	"gpuworks.ai/cloud-agent/internal/store"
)

type executorRuntime struct {
	cubesandbox.Provider
	agentKind string
	gateway   string
	creates   atomic.Int32
	observes  atomic.Int32
}

func (r *executorRuntime) Observe(_ context.Context, s cubesandbox.Scope, id string) (cubesandbox.Sandbox, error) {
	r.observes.Add(1)
	return cubesandbox.Sandbox{AgentKind: r.agentKind, ID: id, OwnerID: s.OwnerID, WorkspaceID: s.WorkspaceID, Known: true, Running: true, GatewayURL: r.gateway, GatewayToken: "gateway-only"}, nil
}
func (r *executorRuntime) Create(_ context.Context, q cubesandbox.CreateRequest) (cubesandbox.Sandbox, error) {
	r.creates.Add(1)
	return cubesandbox.Sandbox{AgentKind: r.agentKind, ID: "sandbox", OwnerID: q.OwnerID, WorkspaceID: q.WorkspaceID, Known: true, Running: true, GatewayURL: r.gateway, GatewayToken: "gateway-only"}, nil
}
func executorFixture(t *testing.T, handler http.Handler, stopped bool) (*Server, store.Task, *executorRuntime) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	if err = db.EnsureRecoverySchema(ctx); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateUser(ctx, store.User{ID: "owner", Email: "executor@test", PasswordHash: []byte("hash")}); err != nil {
		t.Fatal(err)
	}
	ws := store.Workspace{ID: "workspace", UserID: "owner", DeploymentID: "deployment", Model: store.ModelSnapshot{Model: "bound", InstanceEpoch: "epoch", ContextWindow: 16384, MaxOutputTokens: 2048}}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	state := "running"
	if stopped {
		state = "stopped"
	}
	if err = db.SaveLease(ctx, store.Lease{WorkspaceID: ws.ID, SandboxID: "sandbox", OperationID: "operation", State: state, BrokerGeneration: "generation", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	task, created, err := db.SubmitRun(ctx, store.Task{ID: "task", WorkspaceID: ws.ID}, "key", "durable-input")
	if err != nil || !created {
		t.Fatal("enqueue", err)
	}
	gateway := httptest.NewServer(handler)
	t.Cleanup(gateway.Close)
	runtime := &executorRuntime{gateway: gateway.URL}
	life := &app.Lifecycle{Store: db, Runtime: runtime, Idle: time.Hour, TemplateID: "template", Deployment: func(context.Context, store.Workspace) (cubesandbox.Deployment, error) {
		return cubesandbox.Deployment{ID: "deployment", Endpoint: "http://broker/v1", Model: "bound", APIKey: "fixture"}, nil
	}}
	return &Server{Store: db, Life: life, Gateway: &openclaw.Client{HTTP: gateway.Client()}}, task, runtime
}
func executorPrepared(t *testing.T, s *Server, task store.Task) harness.Prepared {
	t.Helper()
	executor := &runExecutor{server: s}
	p, err := executor.Prepare(context.Background(), task)
	if err != nil {
		if p != nil {
			p.Release()
		}
		t.Fatal(err)
	}
	t.Cleanup(p.Release)
	if claimed, err := s.Store.ClaimRun(context.Background(), task.ID); err != nil || !claimed {
		t.Fatal("claim", err)
	}
	return p
}
func gatewayWire(events ...string) string {
	var out strings.Builder
	for _, event := range events {
		out.WriteString("data: ")
		out.WriteString(event)
		out.WriteString("\n\n")
	}
	return out.String()
}

const executorCreated = `{"type":"response.created","response":{"id":"resp-one","status":"in_progress"}}`
const executorCompleted = `{"type":"response.completed","response":{"id":"resp-one","status":"completed"}}`

func TestExecutorRequiresPersistedUniqueNativeTerminal(t *testing.T) {
	cases := []struct {
		name                string
		events              []string
		inject              bool
		wantState           string
		verified, wantError bool
	}{
		{name: "completed", events: []string{executorCreated, executorCompleted}, wantState: "completed", verified: true},
		{name: "native-bind-write-failure", events: []string{executorCreated, executorCompleted}, inject: true, wantError: true},
		{name: "changed-created-id", events: []string{executorCreated, `{"type":"response.created","response":{"id":"resp-two"}}`, executorCompleted}, wantError: true},
		{name: "changed-terminal-id", events: []string{executorCreated, `{"type":"response.completed","response":{"id":"resp-two","status":"completed"}}`}, wantError: true},
		{name: "terminal-without-created", events: []string{executorCompleted}, wantError: true},
		{name: "disconnect-without-terminal", events: []string{executorCreated, `{"type":"response.output_text.delta","delta":"partial"}`}, wantState: "unknown"},
		{name: "terminal-without-status", events: []string{executorCreated, `{"type":"response.completed","response":{"id":"resp-one"}}`}, wantState: "unknown"},
		{name: "failed-nested-status", events: []string{executorCreated, `{"type":"response.completed","response":{"id":"resp-one","status":"failed","error":{"message":"native failure"}}}`}, wantState: "failed", verified: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, task, _ := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, gatewayWire(tc.events...))
			}), false)
			prepared := executorPrepared(t, s, task)
			if tc.inject {
				if _, err := s.Store.DB.Exec(`CREATE TRIGGER reject_binding BEFORE INSERT ON run_events WHEN NEW.type='agent.run.bound' BEGIN SELECT RAISE(ABORT,'injected'); END`); err != nil {
					t.Fatal(err)
				}
			}
			result, err := (&runExecutor{server: s}).Execute(context.Background(), task, prepared)
			if (err != nil) != tc.wantError || result.State != tc.wantState || result.Verified != tc.verified {
				t.Fatalf("result state=%s verified=%v error=%v", result.State, result.Verified, err)
			}
			var nativeID string
			if err = s.Store.DB.QueryRow(`SELECT gateway_run_id FROM tasks WHERE id=?`, task.ID).Scan(&nativeID); err != nil {
				t.Fatal(err)
			}
			wantID := "resp-one"
			if tc.inject || tc.name == "terminal-without-created" {
				wantID = ""
			}
			if nativeID != wantID {
				t.Fatalf("unexpected durable native ID %q", nativeID)
			}
			messages, err := s.Store.Messages(context.Background(), task.WorkspaceID)
			if err != nil || len(messages) != 1 {
				t.Fatal("executor projected uncommitted result", err)
			}
		})
	}
}

func TestExecutorDeltaIsDurableBeforeTerminalAndWriteFailureRetainsUnknown(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "persist-before-terminal", true: "reject-delta"}[reject], func(t *testing.T) {
			release := make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			sent := make(chan struct{})
			s, task, _ := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, gatewayWire(executorCreated, `{"type":"response.output_text.delta","delta":"durable-text"}`))
				w.(http.Flusher).Flush()
				close(sent)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				io.WriteString(w, gatewayWire(executorCompleted))
			}), false)
			prepared := executorPrepared(t, s, task)
			if reject {
				if _, err := s.Store.DB.Exec(`CREATE TRIGGER reject_delta BEFORE INSERT ON run_events WHEN NEW.type='agent.message.delta' BEGIN SELECT RAISE(ABORT,'injected'); END`); err != nil {
					t.Fatal(err)
				}
			}
			type outcome struct {
				result harness.Result
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := (&runExecutor{server: s}).Execute(context.Background(), task, prepared)
				done <- outcome{result, err}
			}()
			<-sent
			if !reject {
				deadline := time.Now().Add(3 * time.Second)
				for {
					events, err := s.Store.Events(context.Background(), task.WorkspaceID, 0, 100)
					if err != nil {
						t.Fatal(err)
					}
					found := false
					for _, event := range events {
						if event.Type == "agent.message.delta" {
							found = true
						}
					}
					if found {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("delta was not durable while Gateway still running")
					}
					time.Sleep(time.Millisecond)
				}
				current, err := s.Store.TaskByID(context.Background(), task.ID)
				if err != nil || current.State != "running" {
					t.Fatal("task settled before terminal", err)
				}
			}
			unblock()
			out := <-done
			if reject {
				if out.err == nil || out.result.Verified {
					t.Fatal("delta persistence failure became verified result")
				}
			} else if out.err != nil || !out.result.Verified || out.result.Text != "durable-text" {
				t.Fatal("verified output lost", out.err)
			}
		})
	}
}

func TestExecutorQueuedWakeAndDisabledOwnerDoNotDispatch(t *testing.T) {
	for _, mode := range []string{"queued-stopped", "disabled-before-prepare", "disabled-before-execute"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			s, task, runtime := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				t.Error("test must not submit native inference")
			}), true)
			ctx := context.Background()
			if mode == "disabled-before-prepare" {
				if err := s.Store.Disable(ctx, "owner"); err != nil {
					t.Fatal(err)
				}
			}
			executor := &runExecutor{server: s}
			prepared, err := executor.Prepare(ctx, task)
			if prepared != nil {
				defer prepared.Release()
			}
			if mode == "disabled-before-prepare" {
				if err == nil || runtime.creates.Load() != 0 || runtime.observes.Load() != 0 {
					t.Fatal("disabled owner reached runtime")
				}
				return
			}
			if err != nil {
				t.Fatal("queued task blocked its own wake", err)
			}
			current, err := s.Store.TaskByID(ctx, task.ID)
			if err != nil || current.State != "queued" || runtime.creates.Load() != 1 {
				t.Fatal("preparation did not retain queued durable state", err)
			}
			if mode == "disabled-before-execute" {
				if _, err = s.Store.ClaimRun(ctx, task.ID); err != nil {
					t.Fatal(err)
				}
				if err = s.Store.Disable(ctx, "owner"); err != nil {
					t.Fatal(err)
				}
				result, err := executor.Execute(ctx, task, prepared)
				if err != nil || result.State != "failed" || !result.Verified {
					t.Fatal("disabled dispatch was not rejected", err)
				}
			}
			if calls.Load() != 0 {
				t.Fatal("unexpected native dispatch")
			}
		})
	}
}

func TestExecutorRunnerRetainsDisconnectedRunAcrossRestart(t *testing.T) {
	var first, second atomic.Int32
	s, task, _ := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request openclaw.Request
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if request.User == "workspace" {
			first.Add(1)
			io.WriteString(w, gatewayWire(executorCreated))
			return
		}
		second.Add(1)
		io.WriteString(w, gatewayWire(executorCreated, executorCompleted))
	}), false)
	newRunner := func() *harness.Runner {
		r, err := harness.New(context.Background(), s.Store, &runExecutor{server: s}, harness.Config{Workers: 1, PollInterval: 10 * time.Millisecond, Acquire: s.claimTask})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := r.Stop(ctx); err != nil {
				t.Error(err)
			}
		})
		return r
	}
	waitState := func(id, state string) {
		deadline := time.Now().Add(3 * time.Second)
		for {
			current, err := s.Store.TaskByID(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			if current.State == state {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("task state=%s expected=%s", current.State, state)
			}
			time.Sleep(time.Millisecond)
		}
	}
	runner := newRunner()
	waitState(task.ID, "unknown")
	if err := runner.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	ws := store.Workspace{ID: "other", UserID: "owner", DeploymentID: "deployment"}
	if err := s.Store.CreateWorkspace(context.Background(), ws); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SaveLease(context.Background(), store.Lease{WorkspaceID: ws.ID, SandboxID: "other-sandbox", State: "running", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Store.SubmitRun(context.Background(), store.Task{ID: "other-task", WorkspaceID: ws.ID}, "other-key", "other-input"); err != nil {
		t.Fatal(err)
	}
	restarted := newRunner()
	waitState("other-task", "completed")
	if err := restarted.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if first.Load() != 1 || second.Load() != 1 {
		t.Fatalf("dispatch counts first=%d second=%d", first.Load(), second.Load())
	}
	current, err := s.Store.TaskByID(context.Background(), task.ID)
	if err != nil || current.State != "unknown" {
		t.Fatal("disconnected run was replayed", err)
	}
}

func TestExecutorQueuedCancellationSharesPreparationOwnership(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel-without-wake", true: "preparation-owns-run"}[busy], func(t *testing.T) {
			var dispatches atomic.Int32
			s, task, runtime := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				dispatches.Add(1)
				t.Error("queued cancellation dispatched inference")
			}), true)
			s.Auth = &auth.Service{Store: s.Store}
			if err := s.Store.NewSession(context.Background(), auth.Hash("cookie"), "owner", time.Now().Add(time.Hour).Unix()); err != nil {
				t.Fatal(err)
			}
			var release func()
			if busy {
				var acquired bool
				release, acquired = s.claimTask(task.ID)
				if !acquired {
					t.Fatal("could not acquire worker preparation ownership")
				}
				defer release()
			}
			req := httptest.NewRequest("POST", "/api/v1/workspaces/workspace/cancel", nil)
			req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "cookie"})
			response := httptest.NewRecorder()
			s.Handler().ServeHTTP(response, req)
			wantStatus, wantState := 200, "failed"
			if busy {
				wantStatus, wantState = 409, "queued"
			}
			if response.Code != wantStatus {
				t.Fatalf("cancel status=%d body=%s", response.Code, response.Body.String())
			}
			current, err := s.Store.TaskByID(context.Background(), task.ID)
			if err != nil || current.State != wantState {
				t.Fatal("cancel task state", current.State, err)
			}
			if runtime.creates.Load() != 0 || runtime.observes.Load() != 0 || dispatches.Load() != 0 {
				t.Fatal("queued cancellation reached runtime")
			}
			if !busy {
				events, err := s.Store.Events(context.Background(), "workspace", 0, 100)
				if err != nil || len(events) != 2 || events[1].Type != "run.failed" {
					t.Fatal("cancel outcome was not durable", err)
				}
			}
		})
	}
}
