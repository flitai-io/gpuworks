package portal

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/harness"
	"gpuworks.ai/cloud-agent/internal/store"
)

// Like the public provider, Create can configure an already reconciled sandbox;
// allocation counts only the initial ambiguous non-idempotent Create operation.
type deferredCreateRuntime struct {
	*executorRuntime
	known       atomic.Bool
	allocations atomic.Int32
	reconciles  atomic.Int32
	configures  atomic.Int32
	mu          sync.Mutex
	operation   string
	rejected    bool
	identityBad bool
}

func (r *deferredCreateRuntime) Create(_ context.Context, q cubesandbox.CreateRequest) (cubesandbox.Sandbox, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.operation == "" {
		r.operation = q.OperationID
		r.allocations.Add(1)
		if r.rejected {
			return cubesandbox.Sandbox{}, &cubesandbox.NotCreatedError{Err: errors.New("authentication rejected before allocation")}
		}
		return cubesandbox.Sandbox{}, &cubesandbox.UnknownOutcomeError{OperationID: q.OperationID, Err: context.DeadlineExceeded}
	}
	if q.OperationID != r.operation || !r.known.Load() {
		r.identityBad = true
		return cubesandbox.Sandbox{}, errors.New("non-idempotent Create was repeated while unresolved")
	}
	r.configures.Add(1)
	return cubesandbox.Sandbox{ID: "reconciled-sandbox", OwnerID: q.OwnerID, WorkspaceID: q.WorkspaceID, Known: true, Running: true, GatewayURL: r.gateway, GatewayToken: "gateway-only"}, nil
}

func (r *deferredCreateRuntime) Reconcile(_ context.Context, s cubesandbox.Scope, operation string) (cubesandbox.Sandbox, error) {
	r.reconciles.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	if operation == "" || operation != r.operation {
		r.identityBad = true
		return cubesandbox.Sandbox{}, errors.New("reconciliation changed operation identity")
	}
	return cubesandbox.Sandbox{ID: "reconciled-sandbox", OwnerID: s.OwnerID, WorkspaceID: s.WorkspaceID, OperationID: operation, Known: r.known.Load(), Running: r.known.Load()}, nil
}

// Each worker release signals that all store writes and activity cleanup have
// finished. A long poll interval makes every retry an explicit Notify, avoiding
// timing-sensitive sleeps and preventing tests from dispatching extra work.
func controlledExecutorRunner(t *testing.T, s *Server) (*harness.Runner, <-chan struct{}) {
	t.Helper()
	done := make(chan struct{}, 8)
	runner, err := harness.New(context.Background(), s.Store, &runExecutor{server: s}, harness.Config{
		Workers: 1, PollInterval: time.Hour,
		Acquire: func(id string) (func(), bool) {
			release, ok := s.claimTask(id)
			if !ok {
				return release, false
			}
			return func() { release(); done <- struct{}{} }, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := runner.Stop(ctx); err != nil {
			t.Error("runner did not release test resources", err)
		}
	})
	return runner, done
}

func awaitExecutorCycle(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("executor cycle did not finish")
	}
}

func TestExecutorPrepareUnknownCreateRetainsQueuedIdentityUntilReconciled(t *testing.T) {
	var dispatches atomic.Int32
	s, task, base := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dispatches.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, gatewayWire(executorCreated, executorCompleted))
	}), true)
	ctx := context.Background()
	if _, err := s.Store.DB.Exec(`DELETE FROM leases WHERE workspace_id=?`, task.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	runtime := &deferredCreateRuntime{executorRuntime: base}
	s.Life.Runtime = runtime
	runner, done := controlledExecutorRunner(t, s)
	awaitExecutorCycle(t, done)
	for attempt := 0; attempt < 4; attempt++ {
		current, err := s.Store.TaskByID(ctx, task.ID)
		if err != nil || current.State != "queued" {
			t.Fatal("ambiguous preparation settled an undispatched task instead of deferring", current.State, err)
		}
		lease, err := s.Store.Lease(ctx, task.WorkspaceID)
		if err != nil || lease.State != "unknown" || lease.OperationID == "" {
			t.Fatal("unknown create operation was not retained", err)
		}
		retry, created, err := s.Store.SubmitRun(ctx, store.Task{ID: "retry-must-not-replace", WorkspaceID: task.WorkspaceID}, "key", "durable-input")
		if err != nil || created || retry.ID != task.ID || retry.State != "queued" {
			t.Fatal("submission retry lost original task/key", err)
		}
		events, err := s.Store.Events(ctx, task.WorkspaceID, 0, 100)
		if err != nil || len(events) != 1 || events[0].Type != "run.accepted" || dispatches.Load() != 0 || runtime.allocations.Load() != 1 || runtime.configures.Load() != 0 {
			t.Fatal("unresolved preparation claimed, dispatched or settled the task", err)
		}
		if attempt < 3 {
			runner.Notify()
			awaitExecutorCycle(t, done)
		}
	}
	if runtime.reconciles.Load() != 3 {
		t.Fatal("unknown retries did not exclusively reconcile original operation")
	}
	runtime.known.Store(true)
	runner.Notify()
	awaitExecutorCycle(t, done)
	current, err := s.Store.TaskByID(ctx, task.ID)
	if err != nil || current.State != "completed" || dispatches.Load() != 1 || runtime.allocations.Load() != 1 || runtime.configures.Load() != 1 {
		t.Fatal("reconciled original task did not execute exactly once", current.State, err)
	}
	runtime.mu.Lock()
	bad := runtime.identityBad
	runtime.mu.Unlock()
	if bad {
		t.Fatal("operation changed or Create was replayed before reconciliation")
	}
	events, err := s.Store.Events(ctx, task.WorkspaceID, 0, 100)
	started := 0
	for _, event := range events {
		if event.Type == "run.started" {
			started++
		}
	}
	if err != nil || started != 1 {
		t.Fatal("original queued task was claimed more than once", err)
	}
}

func TestExecutorPrepareKnownRejectionsStillFailBeforeAgentDispatch(t *testing.T) {
	for _, mode := range []string{"disabled-owner", "configuration", "authentication-rejected"} {
		t.Run(mode, func(t *testing.T) {
			var dispatches atomic.Int32
			s, task, base := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { dispatches.Add(1) }), true)
			ctx := context.Background()
			if _, err := s.Store.DB.Exec(`DELETE FROM leases WHERE workspace_id=?`, task.WorkspaceID); err != nil {
				t.Fatal(err)
			}
			runtime := &deferredCreateRuntime{executorRuntime: base, rejected: true}
			s.Life.Runtime = runtime
			switch mode {
			case "disabled-owner":
				if _, err := s.Store.DB.Exec(`UPDATE users SET disabled=1 WHERE id='owner'`); err != nil {
					t.Fatal(err)
				}
			case "configuration":
				s.Life.TemplateID = ""
			}
			_, done := controlledExecutorRunner(t, s)
			awaitExecutorCycle(t, done)
			current, err := s.Store.TaskByID(ctx, task.ID)
			if err != nil || current.State != "failed" || dispatches.Load() != 0 {
				t.Fatal("known preparation rejection was not terminal before dispatch", current.State, err)
			}
		})
	}
}
