package apps

import (
	"context"
	"fmt"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// worker brings one app instance to its desired state, one step at a time.
type worker struct {
	m    *Manager
	id   string
	kick chan struct{}

	// Guarded by m.mu: what the server wants and what the worker owes it.
	spec          proto.AppDesiredState
	known         bool // a spec arrived (false for removing an ID never held)
	removed       bool
	fresh         bool // the spec changed: earlier failures no longer count
	resend        bool // report the last status again (a new connection)
	cancelAttempt context.CancelFunc

	// Owned by the worker goroutine.
	ep        *endpoint
	up        bool // the container of upGen runs and passed its probe
	upGen     int64
	upSince   time.Time
	stopped   bool // the instance is stopped and its container gone
	failures  int
	retryAt   time.Time
	sandboxOn bool            // the sandbox endpoint was started for this instance
	sandboxNo string          // why it was not, when it was asked for
	lastProbe *proto.AppProbe // what the health probe of this attempt saw last
	last      *proto.AppStatus
	lastSpec  proto.AppDesiredState
}

func (w *worker) wake() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// attempt is one pass of the worker over a snapshot of its desired state.
type attempt struct {
	ctx     context.Context
	cancel  context.CancelFunc
	spec    proto.AppDesiredState
	known   bool
	removed bool
	fresh   bool
	resend  bool
}

func (w *worker) take() attempt {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	ctx, cancel := context.WithCancel(w.m.ctx)
	a := attempt{ctx: ctx, cancel: cancel, spec: w.spec, known: w.known, removed: w.removed, fresh: w.fresh, resend: w.resend}
	w.fresh, w.resend = false, false
	w.cancelAttempt = cancel
	return a
}

func (w *worker) run() {
	defer w.closeEndpoint()
	for {
		a := w.take()
		if a.fresh {
			w.failures, w.retryAt = 0, time.Time{}
		}
		if a.resend && w.last != nil {
			w.emit(*w.last)
		}
		var wait time.Duration
		if a.removed {
			if w.remove(a.ctx) {
				a.cancel()
				if w.m.forget(w) {
					return
				}
				continue // added again meanwhile
			}
			wait = w.backoff()
		} else {
			wait = w.reconcile(a.ctx, a.spec)
		}
		a.cancel()
		if !w.sleep(wait) {
			return
		}
	}
}

// sleep waits for a change, wait (negative: no timer) or shutdown.
func (w *worker) sleep(wait time.Duration) bool {
	var timer <-chan time.Time
	if wait >= 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		timer = t.C
	}
	select {
	case <-w.kick:
	case <-timer:
	case <-w.m.ctx.Done():
		return false
	}
	return w.m.ctx.Err() == nil
}

// backoff counts a failure and returns how long to wait before the next try.
func (w *worker) backoff() time.Duration {
	w.failures++
	d := w.m.cfg.BackoffBase
	for i := 1; i < w.failures && d < w.m.cfg.BackoffMax; i++ {
		d *= 2
	}
	if d > w.m.cfg.BackoffMax {
		d = w.m.cfg.BackoffMax
	}
	w.retryAt = time.Now().Add(d)
	return d
}

// reconcile takes one step toward spec and returns how long to wait before
// the next (negative: until something changes).
func (w *worker) reconcile(ctx context.Context, spec proto.AppDesiredState) time.Duration {
	w.lastSpec = spec
	if !spec.Running {
		if w.stopped {
			return -1
		}
		w.up = false
		if err := w.teardown(ctx); err != nil {
			if ctx.Err() != nil {
				return 0
			}
			w.report(spec, proto.AppFailed, proto.ErrorAppStart, "stop failed: "+err.Error())
			return w.backoff()
		}
		w.stopped = true
		w.report(spec, proto.AppStopped, "", "")
		return -1
	}
	w.stopped = false
	if w.up && w.upGen == spec.Generation {
		return w.checkAlive(ctx, spec)
	}
	if wait := time.Until(w.retryAt); wait > 0 {
		return wait
	}
	code, message := w.start(ctx, spec)
	if code == "" {
		w.up, w.upGen, w.upSince = true, spec.Generation, time.Now()
		return w.m.cfg.LivenessInterval
	}
	w.up = false
	if ctx.Err() != nil {
		return 0 // superseded by a change; the next pass takes it
	}
	w.closeEndpoint()
	failed := proto.AppStatus{ID: w.id, State: proto.AppFailed, Generation: spec.Generation, Code: code, Message: message}
	if code == proto.ErrorAppUnhealthy && w.lastProbe != nil {
		// What the probe saw last: a developer tells a 401 (the health
		// path wants an identity) from a refused connection (the app
		// listens elsewhere). The container stays until the next attempt
		// replaces it, so its logs can be read meanwhile.
		seen := *w.lastProbe
		failed.Probe = &seen
	}
	w.emit(failed)
	return w.backoff()
}

// checkAlive is the periodic check of a running instance: a container that
// exited is reported and recreated after a backoff (it runs with no restart
// policy of its own). A runtime that cannot answer proves nothing.
func (w *worker) checkAlive(ctx context.Context, spec proto.AppDesiredState) time.Duration {
	driver := w.m.driver()
	if driver == nil {
		return w.m.cfg.LivenessInterval
	}
	st, err := driver.Status(ctx, ContainerName(w.id))
	if err != nil {
		w.m.log.Warn("app container check failed", "app_instance", w.id, "err", err)
		return w.m.cfg.LivenessInterval
	}
	if !st.Exists || !st.Running {
		w.up = false
		w.closeEndpoint()
		w.report(spec, proto.AppFailed, proto.ErrorAppStart, exitMessage(st))
		return w.backoff()
	}
	if time.Since(w.upSince) >= w.m.cfg.StableAfter {
		w.failures = 0
	}
	if code, message := w.ensureEndpoint(spec); code != "" {
		// The server moved the gateway port without a new generation and
		// the new one is taken: the app cannot reach its models.
		w.up = false
		w.report(spec, proto.AppFailed, code, message)
		return w.backoff()
	}
	if w.last != nil && !sameSandbox(w.last.Sandbox, w.sandboxStatus(spec)) {
		w.emit(*w.last)
	}
	return w.m.cfg.LivenessInterval
}

// exitMessage says why a container is no longer running.
func exitMessage(st runtime.Status) string {
	switch {
	case !st.Exists:
		return "container is gone"
	case st.OOMKilled:
		return "container was OOM-killed"
	default:
		return fmt.Sprintf("container exited (code %d)", st.ExitCode)
	}
}

// report sends a status of the instance as spec describes it.
func (w *worker) report(spec proto.AppDesiredState, state, code, message string) {
	w.emit(proto.AppStatus{ID: w.id, State: state, Generation: spec.Generation, Code: code, Message: message})
}

// reportWaiting reports that the container runs and the agent waits for it
// to answer its probe; seen is what the probe saw last (nil: not yet).
func (w *worker) reportWaiting(spec proto.AppDesiredState, seen *proto.AppProbe) {
	st := proto.AppStatus{ID: w.id, State: proto.AppStarting, Generation: spec.Generation, Step: proto.AppStepAwaitingHealth,
		Message: "waiting for the app to answer " + probeTarget(spec)}
	if seen != nil {
		copied := *seen
		st.Probe = &copied
		st.Message += " (last: " + probeText(copied) + ")"
	}
	w.emit(st)
}

func (w *worker) reportProgress(spec proto.AppDesiredState, message string, fraction float64, done, total int64) {
	w.emit(proto.AppStatus{ID: w.id, State: proto.AppPulling, Generation: spec.Generation, Message: message, Progress: fraction, BytesDone: done, BytesTotal: total})
}

// emit fills in the sandbox as it is now and sends st.
func (w *worker) emit(st proto.AppStatus) {
	st.Sandbox = w.sandboxStatus(w.lastSpec)
	copied := st
	w.last = &copied
	w.m.cfg.Report(st)
}

func sameSandbox(a, b *proto.AppSandboxStatus) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
