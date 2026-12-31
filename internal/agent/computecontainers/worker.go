package computecontainers

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// worker looks after one compute container's container, one step at a time.
type worker struct {
	m    *Manager
	id   string
	kick chan struct{}
	done chan struct{} // closed when the goroutine ended

	// Guarded by m.mu.
	spec          proto.ComputeContainer
	known         bool
	fresh         bool // the lifecycle changed: a failure held to is let go
	resend        bool // report the last status again (a new connection)
	dropped       bool // no longer listed, or removed: the worker ends
	failure       *failure
	restart       bool // a new start came while the container may still run
	cancelAttempt context.CancelFunc
	held          *cardSet // the cards of the running container
	bound         []string // the host directories bound into the container
	exists        bool     // a container exists, so its disk use can be measured
	disk          diskUse

	// Owned by the worker goroutine.
	last         *proto.ComputeContainerStatus
	ran          bool      // the container ran under this worker since its last start
	lackingSince time.Time // when a step first lacked something (notReady)
	statsAt      time.Time
	cpu          *float64
	memory       *int64
	initPID      int                                   // of the running container, 0 until asked for
	limitsHidden string                                // proto.ComputeContainerStatus.LimitsHidden, "" until looked at
	limitsWarned bool                                  // a failed ShowLimits was logged, the ones after it are not
	programExit  *int                                  // how its program ended, nil while it has not
	snapshot     *proto.ComputeContainerSnapshotStatus // resent with every status
	limitApplied *int64                                // the volume limit last put into force
	limited      bool                                  // and whether the volume cannot grow over it
	limitWarned  bool                                  // a failed try was logged, the ones after it are not
}

type cardSet struct {
	idents  []string
	indexes []int
}

type diskUse struct {
	system, volume *int64
}

func (w *worker) wake() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// interruptLocked cancels the step in flight. The caller holds m.mu.
func (w *worker) interruptLocked() {
	if w.cancelAttempt != nil {
		w.cancelAttempt()
	}
}

// leave takes the worker of a removed compute container off the list. Its goroutine
// ends with the next turn; a body sent again gets a worker of its own.
func (w *worker) leave() {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	if !w.dropped {
		w.leaveLocked()
	}
	w.wake()
}

// leaveLocked: the caller holds m.mu and wakes the worker.
func (w *worker) leaveLocked() {
	w.dropped = true
	delete(w.m.workers, w.id)
	w.m.leaving[w.id] = w.done
}

type attempt struct {
	ctx     context.Context
	cancel  context.CancelFunc
	spec    proto.ComputeContainer
	fresh   bool
	resend  bool
	dropped bool
	failure *failure
	restart bool
}

func (w *worker) take() attempt {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	ctx, cancel := context.WithCancel(w.m.ctx)
	if w.fresh {
		w.failure = nil
	}
	a := attempt{ctx: ctx, cancel: cancel, spec: w.spec, fresh: w.fresh, resend: w.resend, dropped: w.dropped,
		failure: w.failure, restart: w.restart}
	w.fresh, w.resend = false, false
	w.cancelAttempt = cancel
	return a
}

func (w *worker) run() {
	for {
		a := w.take()
		if a.dropped {
			a.cancel()
			return
		}
		if a.resend && w.last != nil {
			w.m.send(*w.last)
		}
		if a.fresh {
			w.ran = false
		}
		var wait time.Duration
		if a.failure == nil {
			wait = w.step(a.ctx, a.spec, a.restart)
		} else {
			wait = w.whileFailed(a.ctx, a.spec, *a.failure)
		}
		a.cancel()
		if !w.sleep(wait) {
			return
		}
	}
}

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

// failure is a step that failed with a code of its own.
type failure struct {
	code, message string
}

func (f *failure) Error() string { return f.code + ": " + f.message }

// notReady is a step that lacks something the node is still getting: after a
// reboot its storages are mounted a moment later than its containers start,
// or much later when the file server went down with it. The step is tried
// again, for at most limit when that is set, and then fails.
type notReady struct {
	failure
	limit time.Duration
}

// failureMessageMax bounds a status message.
const failureMessageMax = 512

// boundMessage keeps s whole when it fits, else its start and its end: a
// runtime says what it was doing first and what went wrong last.
func boundMessage(s string) string {
	if len(s) <= failureMessageMax {
		return s
	}
	const sep = " ... "
	head := 160
	for head > 0 && s[head]&0xC0 == 0x80 {
		head--
	}
	tail := len(s) - (failureMessageMax - head - len(sep))
	for tail < len(s) && s[tail]&0xC0 == 0x80 {
		tail++
	}
	return s[:head] + sep + s[tail:]
}

// after turns a step's error into its outcome: nothing to wait for on success
// (the next step reports the state), a retry when the attempt was superseded,
// or something is not ready yet, else a failure with its code.
func (w *worker) after(spec proto.ComputeContainer, err error) time.Duration {
	if errors.Is(err, context.Canceled) {
		return 0
	}
	var lacking *notReady
	if errors.As(err, &lacking) {
		if w.lackingSince.IsZero() {
			w.lackingSince = time.Now()
		}
		if lacking.limit == 0 || time.Since(w.lackingSince) < lacking.limit {
			gen, binding := w.seen()
			w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerStarting, Code: lacking.code, Message: boundMessage(lacking.message)}, gen, binding)
			return w.m.cfg.Backoff
		}
		err = &lacking.failure
	}
	w.lackingSince = time.Time{}
	if err == nil {
		return 0
	}
	var f *failure
	if errors.As(err, &f) {
		return w.fail(spec, f.code, f.message)
	}
	return w.fail(spec, proto.ErrorComputeContainerStart, err.Error())
}

// seen is the generation and binding of the container last reported, 0 for none.
func (w *worker) seen() (gen, binding int64) {
	if w.last == nil || !w.last.Container {
		return 0, 0
	}
	return w.last.Generation, w.last.Binding
}

// fail reports a failure and holds to it until the lifecycle changes.
func (w *worker) fail(spec proto.ComputeContainer, code, message string) time.Duration {
	message = boundMessage(message)
	w.m.mu.Lock()
	w.failure = &failure{code, message}
	w.m.mu.Unlock()
	w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerFailed, Code: code, Message: message}, 0, 0)
	return -1
}

// report sends st with the container's generation and binding (the body's
// when 0: no container was seen), the last snapshot outcome and what is known
// of the disk, unless it repeats the last report.
func (w *worker) report(spec proto.ComputeContainer, st proto.ComputeContainerStatus, gen, binding int64) {
	st.ID = w.id
	st.Container = gen != 0
	if gen == 0 {
		gen, binding = spec.Generation, spec.Binding
	}
	st.Generation, st.Binding, st.Start = gen, binding, spec.Start
	if st.Snapshot == nil && w.snapshot != nil {
		copied := *w.snapshot
		st.Snapshot = &copied
	}
	if st.State == proto.ComputeContainerRunning {
		st.CPUPercent, st.MemoryBytes, st.ProgramExitCode = w.cpu, w.memory, w.programExit
		st.LimitsHidden = w.limitsHidden
	}
	w.m.mu.Lock()
	st.SystemDiskBytes, st.VolumeBytes = w.disk.system, w.disk.volume
	w.m.mu.Unlock()
	st.VolumeQuota = w.limited
	st.Unisolated = w.m.unisolated(w.m.ctx, spec)
	if w.last != nil && reflect.DeepEqual(*w.last, st) {
		return
	}
	copied := st
	w.last = &copied
	w.m.send(st)
}

func (m *Manager) send(st proto.ComputeContainerStatus) {
	if m.cfg.Report != nil {
		m.cfg.Report(st)
	}
}

// hold records the cards of the running container; nil when none runs.
func (w *worker) hold(cards *cardSet) {
	w.m.mu.Lock()
	w.held = cards
	w.m.mu.Unlock()
}

func (w *worker) setExists(exists bool) {
	w.m.mu.Lock()
	w.exists = exists
	if !exists {
		w.disk, w.held, w.bound = diskUse{}, nil, nil
	}
	w.m.mu.Unlock()
}

// boundOn are the host directories the mounts of spec keep in use. A volume that
// is a disk is bound where it is attached, but uses its storage too.
func (m *Manager) boundOn(spec proto.ComputeContainer, mounts []runtime.Mount) []string {
	out := make([]string, 0, len(mounts)+1)
	for _, mount := range mounts {
		out = append(out, mount.Source)
	}
	if mount := volumeMount(spec); mount != nil {
		if dir, err := m.storageDir(*mount, false, unknownUser); err == nil && !slices.Contains(out, dir) {
			out = append(out, dir)
		}
	}
	return out
}

func (w *worker) setBound(dirs []string) {
	w.m.mu.Lock()
	w.bound = dirs
	w.m.mu.Unlock()
}

func (w *worker) boundDirs() []string {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	return w.bound
}
