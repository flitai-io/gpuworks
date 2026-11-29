// Package harness schedules durable queued runs independently of HTTP clients
// and runtime protocols. Only a successful durable claim permits dispatch.
package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/cloud-agent/internal/store"
)

// ErrDeferred means preparation cannot currently obtain capacity or admission.
// It leaves the run queued; it must never be returned after native dispatch.
var ErrDeferred = errors.New("run preparation deferred")

type Store interface {
	QueuedRunsAfter(context.Context, string, int) ([]store.Task, error)
	TaskByID(context.Context, string) (store.Task, error)
	ClaimRun(context.Context, string) (bool, error)
	FinishRun(context.Context, string, string, string, string) (bool, error)
}

// Prepared owns any activity references acquired before dispatch. Release must
// finish its cleanup before returning; Runner calls it even when claim fails.
type Prepared interface{ Release() }

type RunExecutor interface {
	// Prepare may acquire lifecycle activity and wake the workspace, but must
	// not submit a native run. Durable state remains queued until ClaimRun.
	Prepare(context.Context, store.Task) (Prepared, error)
	Execute(context.Context, store.Task, Prepared) (Result, error)
}

// Verified requires exact terminal evidence from the executor's own protocol.
// An unverified result, dispatch error or interruption becomes unknown, never a
// retry. Reconciliation owns running/unknown runs after process restart.
type Result struct {
	State    string
	Reason   string
	Text     string
	Verified bool
}

type Config struct {
	Workers      int
	PollInterval time.Duration
	TaskTimeout  time.Duration
	// Ready gates queue reads and dispatch. Nil starts immediately.
	Ready <-chan struct{}
	// Acquire shares process ownership with submission and recovery. It must
	// exclude both other workers and recovery before Prepare can wake a runtime.
	Acquire func(string) (release func(), claimed bool)
	// OnError receives bounded operation context, never prompts or result text.
	OnError func(error)
}

type Runner struct {
	store    Store
	executor RunExecutor
	cfg      Config
	ctx      context.Context
	cancel   context.CancelFunc
	notify   chan struct{}
	done     chan struct{}
	slots    chan struct{}
	workers  sync.WaitGroup
	cursor   string // dispatcher-owned keyset cursor; no per-run retry cache
}

// New must receive a process lifetime context, never an HTTP request context.
// Its child context can be stopped without cancelling other process services.
func New(process context.Context, db Store, executor RunExecutor, cfg Config) (*Runner, error) {
	if process == nil || db == nil || executor == nil || cfg.Acquire == nil {
		return nil, errors.New("runner requires process context, store, executor and shared ownership callback")
	}
	if cfg.Workers == 0 {
		cfg.Workers = 1
	}
	if cfg.Workers < 1 || cfg.Workers > 32 {
		return nil, errors.New("runner workers must be between 1 and 32")
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.PollInterval < 10*time.Millisecond {
		return nil, errors.New("runner poll interval must be at least 10ms")
	}
	if cfg.TaskTimeout == 0 {
		cfg.TaskTimeout = 30 * time.Minute
	}
	if cfg.TaskTimeout < time.Millisecond {
		return nil, errors.New("runner task timeout must be positive")
	}
	ctx, cancel := context.WithCancel(process)
	r := &Runner{store: db, executor: executor, cfg: cfg, ctx: ctx, cancel: cancel,
		notify: make(chan struct{}, 1), done: make(chan struct{}), slots: make(chan struct{}, cfg.Workers)}
	go r.loop()
	return r, nil
}

// Notify is only a latency hint after SubmitRun commits; persistence plus the
// poller guarantees queued work survives a missed hint or process restart.
func (r *Runner) Notify() {
	select {
	case r.notify <- struct{}{}:
	default:
	}
}

// Stop waits for workers, lifecycle releases and final store writes. If ctx
// expires the caller must retain the store and retry Stop before closing it.
func (r *Runner) Stop(ctx context.Context) error {
	r.cancel()
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runner) loop() {
	defer close(r.done)
	defer r.workers.Wait()
	if r.cfg.Ready != nil {
		select {
		case <-r.cfg.Ready:
		case <-r.ctx.Done():
			return
		}
	}
	ticker := time.NewTicker(r.cfg.PollInterval)
	defer ticker.Stop()
	for {
		if r.ctx.Err() != nil {
			return
		}
		r.scan()
		select {
		case <-r.ctx.Done():
			return
		case <-r.notify:
		case <-ticker.C:
		}
	}
}

func (r *Runner) scan() {
	if len(r.slots) == cap(r.slots) {
		return
	}
	// Advance through immutable acceptance order rather than repeatedly reading
	// deferred head items. Each poll remains bounded even for a long queue.
	limit := r.cfg.Workers * 4
	runs, err := r.store.QueuedRunsAfter(r.ctx, r.cursor, limit)
	if err != nil {
		r.cursor = ""
		r.report("list queued runs", err)
		return
	}
	for _, run := range runs {
		if r.ctx.Err() != nil {
			return
		}
		if run.State != "queued" {
			r.cursor = run.ID
			continue
		}
		select {
		case r.slots <- struct{}{}:
		default:
			return
		}
		r.cursor = run.ID
		release, claimed := r.cfg.Acquire(run.ID)
		if !claimed {
			<-r.slots
			continue
		}
		if release == nil {
			<-r.slots
			r.report("acquire run ownership", errors.New("claimed ownership has no release callback"))
			continue
		}
		r.workers.Add(1)
		go func(task store.Task) {
			defer r.workers.Done()
			defer func() { <-r.slots }()
			defer release()
			r.run(task)
		}(run)
	}
	if len(runs) < limit {
		r.cursor = ""
	}
}

func (r *Runner) run(task store.Task) {
	ctx, cancel := context.WithTimeout(r.ctx, r.cfg.TaskTimeout)
	defer cancel()
	current, err := r.store.TaskByID(ctx, task.ID)
	if err != nil {
		r.report("read claimed queue item", err)
		return
	}
	if current.ID != task.ID || current.WorkspaceID != task.WorkspaceID {
		r.report("read claimed queue item", errors.New("durable queue identity changed"))
		return
	}
	// A queue snapshot can be stale after another worker finishes and releases
	// ownership. Recheck before Prepare: do not wake a completed run's runtime.
	if current.State != "queued" || ctx.Err() != nil {
		return
	}
	task = current
	prepared, err := r.executor.Prepare(ctx, task)
	if prepared != nil {
		defer prepared.Release()
	}
	if err != nil {
		if errors.Is(err, ErrDeferred) || ctx.Err() != nil {
			return
		}
		r.finish(task.ID, Result{State: "failed", Reason: err.Error(), Verified: true})
		return
	}
	if ctx.Err() != nil {
		return
	}
	if prepared == nil {
		r.finish(task.ID, Result{State: "failed", Reason: "executor preparation returned no lifecycle handle", Verified: true})
		return
	}
	claimed, err := r.store.ClaimRun(ctx, task.ID)
	if err != nil {
		// Claim may have committed even if its response was lost. Never dispatch
		// on an uncertain claim, and never set it back to queued.
		r.report("claim run", err)
		return
	}
	if !claimed {
		return
	}
	if ctx.Err() != nil {
		r.finish(task.ID, Result{State: "unknown", Reason: "runner interrupted after durable claim; reconciliation required"})
		return
	}
	task.State = "running"
	result, err := r.executor.Execute(ctx, task, prepared)
	if err != nil {
		result = Result{State: "unknown", Reason: "executor interrupted or failed after claim; reconciliation required"}
		r.report("execute run", err)
	}
	if (result.State != "completed" && result.State != "failed") || !result.Verified {
		result.State = "unknown"
		if result.Reason == "" {
			result.Reason = "executor returned no verified terminal evidence; reconciliation required"
		}
		// Partial text is not a completed assistant projection.
		result.Text = ""
	}
	if result.State != "completed" {
		result.Text = ""
	}
	r.finish(task.ID, result)
}

func (r *Runner) finish(id string, result Result) {
	// Store bounds apply even to adapter errors and verified large responses.
	// Preserve terminal proof without turning an oversized projection into an
	// unresolved running task; native history remains the complete transcript.
	if len(result.Text) > store.MaxRunOutputBytes {
		result.Text = ""
		result.Reason = "verified completion exceeded the projection budget; native history retained"
	}
	if len(result.Reason) > store.MaxRunReasonBytes {
		result.Reason = strings.ToValidUTF8(result.Reason[:store.MaxRunReasonBytes], "")
	}
	// Shutdown cancels execution, not the bounded durable unknown/terminal write.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := r.store.FinishRun(ctx, id, result.State, result.Reason, result.Text)
	if err != nil {
		r.report("finish run", err)
	}
}

func (r *Runner) report(operation string, err error) {
	if r.cfg.OnError != nil && !errors.Is(err, context.Canceled) {
		r.cfg.OnError(fmt.Errorf("harness %s: %w", operation, err))
	}
}
