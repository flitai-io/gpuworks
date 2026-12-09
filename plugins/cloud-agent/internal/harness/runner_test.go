package harness

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/store"
)

type fixtureStore struct {
	mu                               sync.Mutex
	tasks                            map[string]store.Task
	claims, finishes, queries, reads int
	text                             string
	claimError                       bool
	stale                            bool
}

func newFixture(states ...string) *fixtureStore {
	s := &fixtureStore{tasks: map[string]store.Task{}}
	for i, state := range states {
		id := string(rune('a' + i))
		s.tasks[id] = store.Task{ID: id, WorkspaceID: "workspace", State: state}
	}
	return s
}
func (s *fixtureStore) QueuedRuns(ctx context.Context, limit int) ([]store.Task, error) {
	return s.QueuedRunsAfter(ctx, "", limit)
}
func (s *fixtureStore) QueuedRunsAfter(ctx context.Context, after string, limit int) ([]store.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries++
	var out []store.Task
	for _, task := range s.tasks {
		if task.ID <= after {
			continue
		}
		if task.State == "queued" || s.stale {
			if s.stale {
				task.State = "queued"
			}
			out = append(out, task)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
func (s *fixtureStore) TaskByID(ctx context.Context, id string) (store.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	return s.tasks[id], nil
}
func (s *fixtureStore) ClaimRun(ctx context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tasks[id]
	if t.State != "queued" {
		return false, nil
	}
	t.State = "running"
	s.tasks[id] = t
	s.claims++
	if s.claimError {
		return false, errors.New("claim committed but response lost")
	}
	return true, nil
}
func (s *fixtureStore) FinishRun(ctx context.Context, id, state, reason, text string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if len(reason) > store.MaxRunReasonBytes || len(text) > store.MaxRunOutputBytes {
		return false, errors.New("result exceeds persistence budget")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tasks[id]
	if t.State == "completed" || t.State == "failed" {
		return false, nil
	}
	t.State = state
	t.Error = reason
	s.tasks[id] = t
	s.finishes++
	s.text = text
	return true, nil
}
func (s *fixtureStore) state(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tasks[id].State
}

type ownerFixture struct {
	mu   sync.Mutex
	held map[string]bool
}

func (o *ownerFixture) acquire(id string) (func(), bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.held == nil {
		o.held = map[string]bool{}
	}
	if o.held[id] {
		return func() {}, false
	}
	o.held[id] = true
	var once sync.Once
	return func() { once.Do(func() { o.mu.Lock(); delete(o.held, id); o.mu.Unlock() }) }, true
}

type preparedFixture struct{ release func() }

func (p preparedFixture) Release() {
	if p.release != nil {
		p.release()
	}
}

type executorFixture struct {
	prepare func(context.Context, store.Task) (Prepared, error)
	execute func(context.Context, store.Task, Prepared) (Result, error)
}

func (e executorFixture) Prepare(ctx context.Context, t store.Task) (Prepared, error) {
	if e.prepare != nil {
		return e.prepare(ctx, t)
	}
	return preparedFixture{}, nil
}
func (e executorFixture) Execute(ctx context.Context, t store.Task, p Prepared) (Result, error) {
	if e.execute != nil {
		return e.execute(ctx, t, p)
	}
	return Result{State: "completed", Verified: true, Text: "answer"}, nil
}
func startFixture(t *testing.T, process context.Context, db Store, e RunExecutor, owner *ownerFixture, workers int) *Runner {
	t.Helper()
	r, err := New(process, db, e, Config{Workers: workers, PollInterval: 20 * time.Millisecond, Acquire: owner.acquire})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := r.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
	return r
}
func eventually(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		if check() {
			return
		}
		select {
		case <-deadline:
			t.Fatal("condition did not become true")
		case <-tick.C:
		}
	}
}

func TestAcceptedRunOutlivesRequestDisconnect(t *testing.T) {
	db := newFixture()
	started, finish, disconnected := make(chan struct{}), make(chan struct{}), make(chan struct{})
	e := executorFixture{execute: func(ctx context.Context, _ store.Task, _ Prepared) (Result, error) {
		close(started)
		select {
		case <-finish:
			return Result{State: "completed", Verified: true}, nil
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}}
	r := startFixture(t, context.Background(), db, e, &ownerFixture{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		// Simulate the handler's durable commit before acceptance. The real
		// SQLite acceptance/reopen contract is exercised by durable_test.go.
		db.mu.Lock()
		db.tasks["a"] = store.Task{ID: "a", WorkspaceID: "workspace", State: "queued"}
		db.mu.Unlock()
		r.Notify()
		w.WriteHeader(http.StatusAccepted)
		w.(http.Flusher).Flush()
		<-request.Context().Done()
		close(disconnected)
	}))
	t.Cleanup(server.Close)
	requestCtx, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatal("run was not accepted")
	}
	<-started
	cancelRequest()
	<-disconnected
	if db.state("a") != "running" {
		t.Fatal("disconnect cancelled an accepted task")
	}
	close(finish)
	eventually(t, func() bool { return db.state("a") == "completed" })
}

func TestParallelRunnersExecuteSameTaskOnce(t *testing.T) {
	db := newFixture("queued")
	owner := &ownerFixture{}
	var executions atomic.Int32
	gate := make(chan struct{})
	e := executorFixture{execute: func(ctx context.Context, _ store.Task, _ Prepared) (Result, error) {
		executions.Add(1)
		select {
		case <-gate:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
		return Result{State: "completed", Verified: true}, nil
	}}
	a := startFixture(t, context.Background(), db, e, owner, 4)
	b := startFixture(t, context.Background(), db, e, owner, 4)
	eventually(t, func() bool { return executions.Load() == 1 })
	for i := 0; i < 20; i++ {
		a.Notify()
		b.Notify()
	}
	close(gate)
	eventually(t, func() bool { return db.state("a") == "completed" })
	if executions.Load() != 1 {
		t.Fatal("run dispatched more than once")
	}
}

func TestCapacityDeferredDoesNotClaimOrDispatch(t *testing.T) {
	db := newFixture("queued")
	var busy atomic.Bool
	busy.Store(true)
	var attempts, releases, executions atomic.Int32
	e := executorFixture{prepare: func(context.Context, store.Task) (Prepared, error) {
		attempts.Add(1)
		p := preparedFixture{release: func() { releases.Add(1) }}
		if busy.Load() {
			return p, ErrDeferred
		}
		return p, nil
	}, execute: func(context.Context, store.Task, Prepared) (Result, error) {
		executions.Add(1)
		return Result{State: "completed", Verified: true}, nil
	}}
	r := startFixture(t, context.Background(), db, e, &ownerFixture{}, 1)
	eventually(t, func() bool { return releases.Load() > 0 })
	db.mu.Lock()
	claims := db.claims
	db.mu.Unlock()
	if db.state("a") != "queued" || claims != 0 || executions.Load() != 0 {
		t.Fatal("capacity busy dispatched or claimed work")
	}
	busy.Store(false)
	r.Notify()
	eventually(t, func() bool { return db.state("a") == "completed" })
	eventually(t, func() bool { return releases.Load() == attempts.Load() })
}

func TestWorkerLimitBoundsDispatch(t *testing.T) {
	db := newFixture("queued", "queued", "queued", "queued", "queued", "queued")
	for id, task := range db.tasks {
		task.WorkspaceID = id
		db.tasks[id] = task
	}
	var active, peak atomic.Int32
	gate := make(chan struct{})
	e := executorFixture{execute: func(ctx context.Context, _ store.Task, _ Prepared) (Result, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
		return Result{State: "completed", Verified: true}, nil
	}}
	r := startFixture(t, context.Background(), db, e, &ownerFixture{}, 2)
	eventually(t, func() bool { return active.Load() == 2 })
	db.mu.Lock()
	claims := db.claims
	db.mu.Unlock()
	if claims != 2 {
		t.Fatal("dispatched beyond worker budget")
	}
	close(gate)
	r.Notify()
	eventually(t, func() bool { db.mu.Lock(); defer db.mu.Unlock(); return db.finishes == 6 })
	if peak.Load() > 2 {
		t.Fatal("parallel execution exceeded configured workers")
	}
}

func TestDeferredPrefixCannotStarveBeyondLookahead(t *testing.T) {
	// One worker looks ahead at most four rows. More than a page of deferred
	// placements must not hide the runnable tail forever.
	db := newFixture("queued", "queued", "queued", "queued", "queued", "queued", "queued", "queued", "queued", "queued")
	var deferred atomic.Int32
	e := executorFixture{prepare: func(_ context.Context, task store.Task) (Prepared, error) {
		if task.ID != "j" {
			deferred.Add(1)
			return nil, ErrDeferred
		}
		return preparedFixture{}, nil
	}}
	startFixture(t, context.Background(), db, e, &ownerFixture{}, 1)
	eventually(t, func() bool { return db.state("j") == "completed" })
	if deferred.Load() < 9 || db.state("a") != "queued" {
		t.Fatal("queue cursor skipped or dispatched deferred work")
	}
}

func TestVerifiedPrepareFailureClosesQueuedWithoutDispatch(t *testing.T) {
	db := newFixture("queued")
	var releases, executions atomic.Int32
	e := executorFixture{prepare: func(context.Context, store.Task) (Prepared, error) {
		return preparedFixture{release: func() { releases.Add(1) }}, errors.New("owner account disabled")
	}, execute: func(context.Context, store.Task, Prepared) (Result, error) { executions.Add(1); return Result{}, nil }}
	startFixture(t, context.Background(), db, e, &ownerFixture{}, 1)
	eventually(t, func() bool { return db.state("a") == "failed" })
	eventually(t, func() bool { return releases.Load() == 1 })
	if executions.Load() != 0 {
		t.Fatal("failed preparation dispatched")
	}
}

func TestOversizedResultsPreserveProofWithinStoreBudget(t *testing.T) {
	for _, state := range []string{"completed", "failed"} {
		t.Run(state, func(t *testing.T) {
			db := newFixture("queued")
			e := executorFixture{execute: func(context.Context, store.Task, Prepared) (Result, error) {
				return Result{State: state, Verified: true, Reason: strings.Repeat("界", 2000), Text: strings.Repeat("x", store.MaxRunOutputBytes+1)}, nil
			}}
			r := startFixture(t, context.Background(), db, e, &ownerFixture{}, 1)
			eventually(t, func() bool { return db.state("a") == state })
			r.Stop(context.Background())
			db.mu.Lock()
			defer db.mu.Unlock()
			if db.text != "" || len(db.tasks["a"].Error) > store.MaxRunReasonBytes {
				t.Fatal("result exceeded bounded projection")
			}
		})
	}
}

func TestUnknownAndRunningAreNeverReplayed(t *testing.T) {
	db := newFixture("unknown", "running", "queued")
	var prepares, executes atomic.Int32
	e := executorFixture{prepare: func(context.Context, store.Task) (Prepared, error) { prepares.Add(1); return preparedFixture{}, nil }, execute: func(context.Context, store.Task, Prepared) (Result, error) {
		executes.Add(1)
		return Result{State: "completed", Text: "unverified partial answer"}, nil
	}}
	r := startFixture(t, context.Background(), db, e, &ownerFixture{}, 1)
	eventually(t, func() bool { return db.state("c") == "unknown" })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	// A stale queue batch must also be rejected before Prepare, not only CAS.
	db.mu.Lock()
	db.stale = true
	reads := db.reads
	db.mu.Unlock()
	r2 := startFixture(t, context.Background(), db, e, &ownerFixture{}, 2)
	eventually(t, func() bool { db.mu.Lock(); defer db.mu.Unlock(); return db.reads >= reads+2 })
	if err := r2.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if prepares.Load() != 1 || executes.Load() != 1 || db.text != "" {
		t.Fatal("unknown/running run was replayed or projected as an answer")
	}
}

func TestShutdownCancelsOnlyOwnedExecutionAndWaitsForRelease(t *testing.T) {
	process, cancelProcess := context.WithCancel(context.Background())
	defer cancelProcess()
	db := newFixture("queued")
	started := make(chan struct{})
	releaseStarted := make(chan struct{})
	allowRelease := make(chan struct{})
	e := executorFixture{prepare: func(context.Context, store.Task) (Prepared, error) {
		return preparedFixture{release: func() { close(releaseStarted); <-allowRelease }}, nil
	}, execute: func(ctx context.Context, _ store.Task, _ Prepared) (Result, error) {
		close(started)
		<-ctx.Done()
		return Result{}, ctx.Err()
	}}
	r := startFixture(t, process, db, e, &ownerFixture{}, 1)
	<-started
	stopped := make(chan error, 1)
	go func() { stopped <- r.Stop(context.Background()) }()
	<-releaseStarted
	select {
	case <-stopped:
		t.Fatal("Stop returned before lifecycle release")
	default:
	}
	if process.Err() != nil {
		t.Fatal("runner cancelled parent process context")
	}
	if db.state("a") != "unknown" {
		t.Fatal("shutdown did not persist unknown before release")
	}
	close(allowRelease)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	db.mu.Lock()
	finishes := db.finishes
	db.mu.Unlock()
	if finishes != 1 {
		t.Fatal("shutdown finalization did not finish exactly once")
	}
}

func TestPrepareCancellationKeepsQueuedAndUncertainClaimNeverDispatches(t *testing.T) {
	t.Run("prepare cancelled", func(t *testing.T) {
		db := newFixture("queued")
		started := make(chan struct{})
		var release atomic.Int32
		e := executorFixture{prepare: func(ctx context.Context, _ store.Task) (Prepared, error) {
			close(started)
			<-ctx.Done()
			return preparedFixture{release: func() { release.Add(1) }}, ctx.Err()
		}}
		r := startFixture(t, context.Background(), db, e, &ownerFixture{}, 1)
		<-started
		if err := r.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		if db.state("a") != "queued" || release.Load() != 1 {
			t.Fatal("pre-dispatch cancellation lost queued intent or lifecycle")
		}
	})
	t.Run("claim response lost", func(t *testing.T) {
		db := newFixture("queued")
		db.claimError = true
		var executions atomic.Int32
		e := executorFixture{execute: func(context.Context, store.Task, Prepared) (Result, error) { executions.Add(1); return Result{}, nil }}
		r := startFixture(t, context.Background(), db, e, &ownerFixture{}, 1)
		eventually(t, func() bool { return db.state("a") == "running" })
		r.Stop(context.Background())
		if executions.Load() != 0 {
			t.Fatal("uncertain claim dispatched native work")
		}
	})
}
