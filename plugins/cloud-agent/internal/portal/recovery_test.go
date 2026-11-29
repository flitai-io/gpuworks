package portal

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

type recoveryRuntime struct {
	cubesandbox.Provider
	output  string
	command string
	calls   int
	running bool
	gate    chan struct{}
	started chan struct{}
}

func (r *recoveryRuntime) Observe(_ context.Context, scope cubesandbox.Scope, id string) (cubesandbox.Sandbox, error) {
	return cubesandbox.Sandbox{ID: id, OwnerID: scope.OwnerID, WorkspaceID: scope.WorkspaceID, Known: true, Running: r.running}, nil
}
func (r *recoveryRuntime) Exec(_ context.Context, s cubesandbox.Scope, id string, q cubesandbox.ExecRequest) (cubesandbox.ExecResult, error) {
	if s.OwnerID != "owner" || s.WorkspaceID != "workspace" || id != "sandbox" {
		return cubesandbox.ExecResult{}, errors.New("unexpected resource ownership")
	}
	r.calls++
	r.command = q.Command
	if r.started != nil {
		close(r.started)
	}
	if r.gate != nil {
		<-r.gate
	}
	return cubesandbox.ExecResult{Stdout: r.output}, nil
}
func recoveryFixture(t *testing.T) (*Server, store.Workspace, *recoveryRuntime) {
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
	if err = db.CreateUser(ctx, store.User{ID: "owner", Email: "recover@test", PasswordHash: []byte("hash")}); err != nil {
		t.Fatal(err)
	}
	ws := store.Workspace{ID: "workspace", UserID: "owner", DeploymentID: "deployment"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveLease(ctx, store.Lease{WorkspaceID: ws.ID, SandboxID: "sandbox", OperationID: "operation", State: "running", BrokerGeneration: "expired", BrokerExpiresAt: time.Now().Add(-time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	if err = db.StartTask(ctx, store.Task{ID: "task", WorkspaceID: ws.ID, State: "running"}); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordGatewayRun(ctx, "task", "resp_owned"); err != nil {
		t.Fatal(err)
	}
	runtime := &recoveryRuntime{running: true, output: `{"runId":"resp_owned","status":"ok","startedAt":100,"endedAt":200}`}
	return &Server{Store: db, Life: &app.Lifecycle{Store: db, Runtime: runtime, Idle: time.Hour}}, ws, runtime
}
func TestRecoveryRequiresExactPositiveTerminalEvidence(t *testing.T) {
	for _, test := range []struct {
		name, wire, state string
		wantError         bool
	}{
		{"completed", `{"runId":"resp_owned","status":"ok","startedAt":100,"endedAt":200}`, "completed", false},
		{"unproven error", `{"runId":"resp_owned","status":"error","endedAt":200,"error":"failed"}`, "", false},
		{"timeout", `{"runId":"resp_owned","status":"timeout"}`, "", false},
		{"queued", `{"runId":"resp_owned","status":"pending"}`, "", false},
		{"provisional", `{"runId":"resp_owned","status":"error","endedAt":200,"pendingError":true}`, "", false},
		{"another run", `{"runId":"resp_other","status":"ok","endedAt":200}`, "", true},
		{"no end timestamp", `{"runId":"resp_owned","status":"ok"}`, "", true},
		{"reversed timestamps", `{"runId":"resp_owned","status":"ok","startedAt":300,"endedAt":200}`, "", true},
		{"unknown", `{"runId":"resp_owned","status":"idle"}`, "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, err := confirmedRun(test.wire, "resp_owned")
			if state != test.state || (err != nil) != test.wantError {
				t.Fatalf("state=%q err=%v", state, err)
			}
		})
	}
}
func TestRecoverySettlesOrphanWithoutReplayingOrInventingHistory(t *testing.T) {
	s, ws, runtime := recoveryFixture(t)
	ctx := context.Background()
	if err := s.Store.AddMessage(ctx, ws.ID, "user", "original request"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(runtime.command, "gateway call agent.wait") || !strings.Contains(runtime.command, "resp_owned") || strings.Contains(runtime.command, "chat.send") {
		t.Fatal("recovery did not observe the exact public run")
	}
	if active, err := s.Store.ActiveTasks(ctx, ws.ID); err != nil || active {
		t.Fatal("confirmed completion kept workspace locked", err)
	}
	messages, err := s.Store.Messages(ctx, ws.ID)
	if err != nil || len(messages) != 1 {
		t.Fatal("invented an assistant history projection", err)
	}
	if err = s.ReconcileWorkspace(ctx, ws); err != nil || runtime.calls != 1 {
		t.Fatal("repeated terminal recovery re-executed work", err)
	}
	if err = s.Store.StartTask(ctx, store.Task{ID: "next", WorkspaceID: ws.ID, State: "running"}); err != nil {
		t.Fatal("confirmed task prevented next request", err)
	}
}
func TestRecoveryKeepsLiveAndUnknownTasksAndDoesNotWakePausedRuntime(t *testing.T) {
	s, ws, runtime := recoveryFixture(t)
	ctx := context.Background()
	release := s.TrackTask("task")
	if err := s.ReconcileWorkspace(ctx, ws); err != nil || runtime.calls != 0 {
		t.Fatal("recovery raced live handler", err)
	}
	release()
	release()
	runtime.output = `{"runId":"resp_owned","status":"timeout"}`
	if err := s.ReconcileWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if active, err := s.Store.ActiveTasks(ctx, ws.ID); err != nil || !active {
		t.Fatal("timeout released unresolved task", err)
	}
	runtime.running = false
	before := runtime.calls
	if err := s.ReconcileWorkspace(ctx, ws); err == nil || runtime.calls != before {
		t.Fatal("recovery executed against paused runtime")
	}
}
func TestRecoveryRejectsWrongOwnerAndDisabledAccount(t *testing.T) {
	s, ws, runtime := recoveryFixture(t)
	forged := ws
	forged.UserID = "another-owner"
	if err := s.ReconcileWorkspace(context.Background(), forged); err == nil || runtime.calls != 0 {
		t.Fatal("recovery crossed owner boundary")
	}
	if err := s.Store.Disable(context.Background(), ws.UserID); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileWorkspace(context.Background(), ws); err == nil || runtime.calls != 0 {
		t.Fatal("disabled owner recovered runtime")
	}
}

func TestRecoveryWithoutRunIdentityRecordsUnknownInsteadOfGuessing(t *testing.T) {
	s, ws, runtime := recoveryFixture(t)
	ctx := context.Background()
	if _, err := s.Store.DB.ExecContext(ctx, `UPDATE tasks SET gateway_run_id='' WHERE id='task'`); err != nil {
		t.Fatal(err)
	}
	release := s.TrackTask("task")
	if err := s.ReconcileWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.Store.Tasks(ctx, ws.ID)
	if err != nil || tasks[0].State != "running" {
		t.Fatal("relabeled a live task with no created event", err)
	}
	release()
	if err = s.ReconcileWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	tasks, err = s.Store.Tasks(ctx, ws.ID)
	if err != nil || tasks[0].State != "unknown" || !strings.Contains(tasks[0].Error, "identity") {
		t.Fatal("unidentified interrupted task was not explicit", err)
	}
	if runtime.calls != 0 {
		t.Fatal("guessed a Gateway run from current history")
	}
}

func TestRecoveryConcurrentObserversDoNotSettleOrArchiveTwice(t *testing.T) {
	s, ws, runtime := recoveryFixture(t)
	runtime.gate = make(chan struct{})
	runtime.started = make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(runtime.gate) }) }
	finished := make(chan error, 1)
	t.Cleanup(func() {
		release()
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
		}
	})
	go func() { finished <- s.ReconcileWorkspace(context.Background(), ws) }()
	select {
	case <-runtime.started:
	case <-time.After(5 * time.Second):
		t.Fatal("first observer never reached Gateway")
	}
	if err := s.ReconcileWorkspace(context.Background(), ws); err != nil {
		t.Fatal(err)
	}
	if runtime.calls != 1 {
		t.Fatal("concurrent observer duplicated run observation")
	}
	release()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
		finished <- nil
	case <-time.After(5 * time.Second):
		t.Fatal("recovery did not finish")
	}
}
