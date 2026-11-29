package app

import (
	"context"
	"errors"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeRuntime struct {
	cubesandbox.Provider
	creates   atomic.Int32
	stops     atomic.Int32
	saveErr   error
	known     bool
	active    bool
	confirmed bool
	createErr error
	state     string
}

func (f *fakeRuntime) Create(_ context.Context, r cubesandbox.CreateRequest) (cubesandbox.Sandbox, error) {
	f.creates.Add(1)
	if f.createErr != nil {
		return cubesandbox.Sandbox{}, f.createErr
	}
	time.Sleep(time.Millisecond)
	return cubesandbox.Sandbox{ID: "sandbox", Known: true, Running: true}, nil
}
func (f *fakeRuntime) Observe(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error) {
	return cubesandbox.Sandbox{Known: f.known, Running: f.state != "paused", State: f.state, TaskActive: f.active}, nil
}
func (f *fakeRuntime) Persist(context.Context, cubesandbox.Scope, string) (cubesandbox.PersistResult, error) {
	return cubesandbox.PersistResult{Confirmed: f.confirmed}, f.saveErr
}
func (f *fakeRuntime) Stop(context.Context, cubesandbox.Scope, string, cubesandbox.PersistResult) error {
	f.stops.Add(1)
	return nil
}
func setup(t *testing.T) (*Lifecycle, store.Workspace, *fakeRuntime) {
	t.Helper()
	db, e := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.DB.Close() })
	ctx := context.Background()
	if e = db.CreateUser(ctx, store.User{ID: "owner", Email: "owner@test", PasswordHash: []byte("hash")}); e != nil {
		t.Fatal(e)
	}
	w := store.Workspace{ID: "workspace", UserID: "owner", DeploymentID: "deploy", CreatedAt: time.Now().Unix()}
	if e = db.CreateWorkspace(ctx, w); e != nil {
		t.Fatal(e)
	}
	f := &fakeRuntime{known: true, confirmed: true}
	return &Lifecycle{Store: db, Runtime: f, Idle: time.Second, TemplateID: "template", Deployment: func(context.Context, store.Workspace) (cubesandbox.Deployment, error) {
		return cubesandbox.Deployment{ID: "deploy"}, nil
	}}, w, f
}
func TestConcurrentWakeCreatesOneSandbox(t *testing.T) {
	l, w, f := setup(t)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := l.Wake(context.Background(), w); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if f.creates.Load() != 1 {
		t.Fatalf("created %d sandboxes", f.creates.Load())
	}
}
func makeIdle(t *testing.T, l *Lifecycle, w store.Workspace) {
	t.Helper()
	lease, e := l.Store.Lease(context.Background(), w.ID)
	if e != nil {
		t.Fatal(e)
	}
	lease.LastActive = time.Now().Add(-time.Hour).Unix()
	if e = l.Store.SaveLease(context.Background(), lease); e != nil {
		t.Fatal(e)
	}
}
func TestSaveFailureDoesNotReleaseSandbox(t *testing.T) {
	l, w, f := setup(t)
	if _, e := l.Wake(context.Background(), w); e != nil {
		t.Fatal(e)
	}
	makeIdle(t, l, w)
	f.saveErr = errors.New("disk full")
	if e := l.Reap(context.Background()); e == nil {
		t.Fatal("expected save failure")
	}
	if f.stops.Load() != 0 {
		t.Fatal("stopped sandbox after failed persistence")
	}
	lease, _ := l.Store.Lease(context.Background(), w.ID)
	if lease.State != "running" {
		t.Fatal(lease.State)
	}
}
func TestUnknownObservationDoesNotCreateReplacement(t *testing.T) {
	l, w, f := setup(t)
	if _, e := l.Wake(context.Background(), w); e != nil {
		t.Fatal(e)
	}
	f.known = false
	if _, e := l.Wake(context.Background(), w); e == nil {
		t.Fatal("expected unknown state error")
	}
	if f.creates.Load() != 1 {
		t.Fatal("unknown lease replaced")
	}
}
func TestDurableTaskSurvivesRestartAndPreventsReap(t *testing.T) {
	l, w, f := setup(t)
	ctx := context.Background()
	if _, e := l.Wake(ctx, w); e != nil {
		t.Fatal(e)
	}
	makeIdle(t, l, w)
	if e := l.Store.StartTask(ctx, store.Task{ID: "task", WorkspaceID: w.ID, State: "unknown"}); e != nil {
		t.Fatal(e)
	}
	l.locks = nil
	if e := l.Reap(ctx); e != nil {
		t.Fatal(e)
	}
	if f.stops.Load() != 0 {
		t.Fatal("reaped unresolved task after restart")
	}
}
func TestTaskActivityAndUnconfirmedSavePreventStop(t *testing.T) {
	l, w, f := setup(t)
	_, done, e := l.Activity(context.Background(), w)
	if e != nil {
		t.Fatal(e)
	}
	makeIdle(t, l, w)
	if e = l.Reap(context.Background()); e != nil {
		t.Fatal(e)
	}
	if f.stops.Load() != 0 {
		t.Fatal("reaped active task")
	}
	done()
	done()
	makeIdle(t, l, w)
	f.confirmed = false
	if e = l.Reap(context.Background()); e == nil {
		t.Fatal("expected unconfirmed snapshot rejection")
	}
	if f.stops.Load() != 0 {
		t.Fatal("stopped without confirmed snapshot")
	}
}

func (f *fakeRuntime) Reconcile(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error) {
	return cubesandbox.Sandbox{Known: false}, nil
}
func TestUnknownCreateNeverRetriesAbsentReconcile(t *testing.T) {
	l, w, f := setup(t)
	f.createErr = &cubesandbox.UnknownOutcomeError{OperationID: "operation", Err: errors.New("connection lost after create")}
	if _, e := l.Wake(context.Background(), w); e == nil {
		t.Fatal("expected create error")
	}
	lease, e := l.Store.Lease(context.Background(), w.ID)
	if e != nil || lease.State != "unknown" {
		t.Fatalf("unknown outcome not durable: %s %v", lease.State, e)
	}
	l.locks = nil
	if _, e = l.Wake(context.Background(), w); e == nil {
		t.Fatal("empty reconciliation should retain unknown")
	}
	if f.creates.Load() != 1 {
		t.Fatal("retried non-idempotent create after unknown outcome")
	}
}

func TestDrainRejectsActiveWorkAndRetainsRuntime(t *testing.T) {
	l, w, f := setup(t)
	_, done, e := l.Activity(context.Background(), w)
	if e != nil {
		t.Fatal(e)
	}
	if e = l.Drain(context.Background()); e == nil {
		t.Fatal("drained active task")
	}
	if f.stops.Load() != 0 {
		t.Fatal("stopped active runtime")
	}
	done()
	if _, e = l.Wake(context.Background(), w); e != nil {
		t.Fatal("failed drain left plugin disabled")
	}
	if e = l.Drain(context.Background()); e != nil {
		t.Fatal(e)
	}
	if f.stops.Load() != 1 {
		t.Fatal("successful drain did not stop persisted runtime")
	}
	if _, e = l.Wake(context.Background(), w); e == nil {
		t.Fatal("wake accepted after drain")
	}
}

func TestReapCompletesPausedRuntimeAfterLostConfirmation(t *testing.T) {
	l, w, f := setup(t)
	if _, e := l.Wake(context.Background(), w); e != nil {
		t.Fatal(e)
	}
	makeIdle(t, l, w)
	f.state = "paused"
	if e := l.Reap(context.Background()); e != nil {
		t.Fatal(e)
	}
	lease, e := l.Store.Lease(context.Background(), w.ID)
	if e != nil {
		t.Fatal(e)
	}
	if lease.State != "stopped" || lease.BrokerGeneration != "" || lease.BrokerExpiresAt != 0 {
		t.Fatal("paused runtime retained active broker lease")
	}
	if f.stops.Load() != 1 {
		t.Fatal("paused runtime was not confirmed")
	}
}

func TestPolicyUpdateRetainsActiveTaskOwnership(t *testing.T) {
	l, w, f := setup(t)
	_, done, e := l.Activity(context.Background(), w)
	if e != nil {
		t.Fatal(e)
	}
	makeIdle(t, l, w)
	l.SetPolicy(time.Second, 4)
	if e = l.Reap(context.Background()); e != nil {
		t.Fatal(e)
	}
	if f.stops.Load() != 0 {
		t.Fatal("policy update lost task activity")
	}
	done()
	idle, capacity := l.Policy()
	if idle != time.Second || capacity != 4 {
		t.Fatal("policy not updated")
	}
}

func TestExpiredBrokerDoesNotReconfigureUnknownTask(t *testing.T) {
	l, w, f := setup(t)
	ctx := context.Background()
	if _, e := l.Wake(ctx, w); e != nil {
		t.Fatal(e)
	}
	lease, e := l.Store.Lease(ctx, w.ID)
	if e != nil {
		t.Fatal(e)
	}
	lease.BrokerExpiresAt = time.Now().Add(-time.Minute).Unix()
	if e = l.Store.SaveLease(ctx, lease); e != nil {
		t.Fatal(e)
	}
	if e = l.Store.StartTask(ctx, store.Task{ID: "unresolved", WorkspaceID: w.ID, State: "unknown"}); e != nil {
		t.Fatal(e)
	}
	if _, e = l.Wake(ctx, w); e == nil {
		t.Fatal("reconfigured sandbox with unresolved task")
	}
	if f.creates.Load() != 1 {
		t.Fatal("restarted Gateway on expired token during unknown task")
	}
}
