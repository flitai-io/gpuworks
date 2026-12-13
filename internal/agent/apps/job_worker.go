package apps

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// jobWorker brings one job run to its end, one step at a time.
type jobWorker struct {
	m    *Manager
	id   string
	kick chan struct{}

	// Guarded by m.jobs.mu.
	spec          proto.AppJobRun
	known         bool // a body arrived (false for removing an ID never held)
	removed       bool
	resend        bool // report the last status again (a new connection)
	ended         bool // a final state was reported: the cards are let go
	cancelAttempt context.CancelFunc
	// container is the run's container on this node once it is known
	// (containerFor); "" until then.
	container string

	// Owned by the worker goroutine.
	last      *proto.AppJobRunStatus
	created   bool   // this worker created the container
	canceling bool   // SIGTERM was sent for a cancel
	prepared  string // the image to launch, once pulled for a rank that waits
	// ep is the run's node-local endpoint while it has not ended; prog
	// what the worker knows of its progress file.
	ep   *endpoint
	prog progress
}

func (w *jobWorker) wake() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// holds reports whether the run's cards are this agent's own now; m.jobs.mu
// is held.
func (w *jobWorker) holds() bool {
	return w.known && !w.removed && !w.spec.Done && !w.ended
}

type jobAttempt struct {
	ctx     context.Context
	cancel  context.CancelFunc
	spec    proto.AppJobRun
	removed bool
	resend  bool
	ended   bool
}

func (w *jobWorker) take() jobAttempt {
	w.m.jobs.mu.Lock()
	defer w.m.jobs.mu.Unlock()
	ctx, cancel := context.WithCancel(w.m.ctx)
	a := jobAttempt{ctx: ctx, cancel: cancel, spec: w.spec, removed: w.removed, resend: w.resend, ended: w.ended}
	w.resend = false
	w.cancelAttempt = cancel
	return a
}

func (w *jobWorker) run() {
	for {
		a := w.take()
		if a.resend && w.last != nil {
			w.m.cfg.ReportJob(*w.last)
		}
		var wait time.Duration
		switch {
		case a.removed:
			if w.remove(a.ctx, a.spec) {
				a.cancel()
				if w.m.forgetJob(w) {
					return
				}
				continue // added again meanwhile
			}
			wait = w.m.cfg.BackoffBase
		case a.spec.Done:
			wait = w.settleDone(a.ctx, a.spec)
		case a.ended:
			wait = -1
		default:
			wait = w.step(a.ctx, a.spec)
		}
		a.cancel()
		if !w.sleep(wait) {
			return
		}
	}
}

// sleep waits for a change, wait (negative: no timer) or shutdown.
func (w *jobWorker) sleep(wait time.Duration) bool {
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

// step takes the run one step toward its end and returns how long to wait
// before the next (negative: until something changes).
func (w *jobWorker) step(ctx context.Context, spec proto.AppJobRun) time.Duration {
	driver := w.m.driver()
	if !runsContainers(driver) {
		w.end(proto.AppJobFailed, nil, proto.ErrorAppRuntimeUnsupported, "this node's runtime cannot run job containers")
		return -1
	}
	name := w.containerFor(spec)
	st, err := driver.Status(ctx, name)
	if err != nil {
		if ctx.Err() == nil {
			w.m.log.Warn("job run container check failed", "job_run", w.id, "err", err)
		}
		return w.m.cfg.JobPoll
	}
	switch {
	case st.Exists && st.Running:
		if spec.Cancel {
			return w.cancel(ctx, driver, name, spec)
		}
		if err := w.openJobEndpoint(spec); err != nil {
			// An adopted container's endpoint: the run goes on without it.
			w.m.log.Warn("job run endpoint not reopened", "job_run", w.id, "err", err)
		}
		w.report(proto.AppJobRunStatus{ID: w.id, State: proto.AppJobRunning, ProgressFile: w.pollProgress(time.Now())})
		return w.m.cfg.JobPoll
	case st.Exists:
		w.verdict(ctx, driver, name, st, spec.Cancel || w.canceling)
		return -1
	case spec.Cancel:
		w.end(proto.AppJobCanceled, nil, "", "canceled before the job started")
		return -1
	case w.endRecorded():
		return -1
	case w.created || spec.Started || w.m.jobMarked(w.id):
		// Created once already: starting it again would run the job twice.
		w.end(proto.AppJobFailed, nil, proto.ErrorAppJobContainerLost, "the job's container is gone and its exit was not seen")
		return -1
	}
	if spec.WaitForRanks {
		// A rank of a run over several nodes: pull now, start when every
		// rank has its image, so the ranks meet within moments.
		if w.prepared == "" {
			launch, err := w.prepare(ctx, driver, spec)
			if err != nil {
				return w.startFailed(ctx, err)
			}
			w.prepared = launch
		}
		w.report(proto.AppJobRunStatus{ID: w.id, State: proto.AppJobReady})
		return -1
	}
	if err := w.start(ctx, driver, name, spec); err != nil {
		return w.startFailed(ctx, err)
	}
	return w.m.cfg.JobPoll
}

// endRecorded reports the run's recorded final status, if its container
// exited and was removed (its log captured) before the server took the
// report: the end, never a lost container.
func (w *jobWorker) endRecorded() bool {
	final, ok := w.m.readFinal(w.id)
	if ok {
		w.endWith(final)
	}
	return ok
}

// containerFor is the run's container on this node: the one its created
// marker names (this agent made it, under that name, perhaps before it named
// ranks), else the one the run's body names. A body of a run that has ended
// may not name its rank, so a name taken from it is settled only from a
// body of a run to bring along.
func (w *jobWorker) containerFor(spec proto.AppJobRun) string {
	w.m.jobs.mu.Lock()
	name := w.container
	w.m.jobs.mu.Unlock()
	if name != "" {
		return name
	}
	name, settled := w.m.markedJobContainer(w.id)
	if !settled {
		name, settled = JobContainerName(w.id, spec.Rank, spec.Ranks), !spec.Done
	}
	if settled {
		w.m.jobs.mu.Lock()
		if w.container == "" {
			w.container = name
		}
		name = w.container
		w.m.jobs.mu.Unlock()
	}
	return name
}

// startFailed ends the run for a start that failed, unless the attempt was
// superseded (a cancel, a removal), which the next step takes up.
func (w *jobWorker) startFailed(ctx context.Context, err error) time.Duration {
	if ctx.Err() != nil {
		return 0
	}
	var failure *jobFailure
	if errors.As(err, &failure) {
		w.end(proto.AppJobFailed, nil, failure.code, failure.message)
		return -1
	}
	w.end(proto.AppJobFailed, nil, proto.ErrorAppJobStart, err.Error())
	return -1
}

// jobFailure is a start that failed with a code of its own.
type jobFailure struct {
	code, message string
}

func (f *jobFailure) Error() string { return f.code + ": " + f.message }

// prepare pulls the run's image and returns the reference to launch.
func (w *jobWorker) prepare(ctx context.Context, driver runtime.Driver, spec proto.AppJobRun) (string, error) {
	req := pullRequest{ref: spec.Image, candidates: spec.ImagePullCandidates}
	req.opts.LaunchIntent, req.opts.NodeProxy = true, true
	if len(req.candidates) == 0 {
		req.candidates = []proto.ImagePullCandidate{{Ref: spec.Image}}
	}
	launch, err := prepareImage(ctx, w.m.cfg.Puller, driver, req, w.m.log.With("job_run", w.id), func(ev pullEvent) {
		w.report(proto.AppJobRunStatus{ID: w.id, State: proto.AppJobPulling, Message: ev.message, Progress: ev.fraction, BytesDone: ev.done, BytesTotal: ev.total})
	})
	if err != nil {
		return "", &jobFailure{proto.ErrorAppImagePull, err.Error()}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return launch, nil
}

// start pulls the run's image (unless a rank that waited has it), prepares
// its mounts and cards, and creates its container, once.
func (w *jobWorker) start(ctx context.Context, driver runtime.Driver, name string, spec proto.AppJobRun) error {
	launch := w.prepared
	if launch == "" {
		var err error
		if launch, err = w.prepare(ctx, driver, spec); err != nil {
			return err
		}
	}
	mounts, err := w.m.resolveMounts(spec.App, spec.Mounts, driver)
	if err != nil {
		return &jobFailure{proto.ErrorAppMount, err.Error()}
	}
	models, err := modelMounts(spec)
	if err != nil {
		return err
	}
	mounts = append(mounts, models...)
	if err := w.openJobEndpoint(spec); err != nil {
		return err
	}
	ws := buildJobWorkload(spec, launch, mounts, w.m.cfg.Network(), w.m.cfg.Timezone())
	ws.Name = name
	w.m.ownerLabel(ws.Labels)
	var missing []string
	if ws.DockerArgs, missing = dropMissingDevices(ws.DockerArgs, w.m.cfg.DevicePathExists); len(missing) > 0 {
		w.m.log.Info("job run started without devices this node does not have", "job_run", w.id, "devices", missing)
	}
	if spec.Privileged && !runtime.SupportsPrivileged(driver) {
		return &jobFailure{proto.ErrorAppPrivilegedUnsupported, "this node's runtime cannot run a privileged container"}
	}
	if err := w.m.prepareJobResult(w.id, &ws); err != nil {
		return &jobFailure{proto.ErrorAppJobStart, "prepare the job's result directory: " + err.Error()}
	}
	if _, ok := ws.Env[EnvResultFile]; ok {
		ws.Env[EnvProgressFile] = proto.AppJobResultDir + "/" + proto.AppJobProgressName
	}
	if len(spec.GPUIndexes) > 0 {
		if w.m.cfg.GrantDevices == nil {
			return &jobFailure{proto.ErrorAppJobDevices, "this agent cannot grant cards to a job"}
		}
		if err := w.m.cfg.GrantDevices(&ws, spec.GPUIndexes); err != nil {
			return &jobFailure{proto.ErrorAppJobDevices, err.Error()}
		}
	}
	if err := w.m.writeJobMarker(w.id, name); err != nil {
		// Without the marker a restarted agent could not tell a container
		// that vanished from one never made, and might run the job twice.
		code, message := startFailure(err, proto.ErrorAppJobStart)
		return &jobFailure{code, "record the job's container: " + message}
	}
	w.created = true
	if _, err := driver.Run(ctx, ws); err != nil {
		if ctx.Err() == nil {
			code, message := startFailure(err, proto.ErrorAppJobStart)
			return &jobFailure{code, message}
		}
		return ctx.Err()
	}
	w.report(proto.AppJobRunStatus{ID: w.id, State: proto.AppJobRunning})
	return nil
}

// cancel ends a running job: SIGTERM, the run's grace, then SIGKILL. A
// runtime that cannot signal is stopped (its own graceful stop, then a
// kill). The run then ends canceled with the job's exit code.
func (w *jobWorker) cancel(ctx context.Context, driver runtime.Driver, name string, spec proto.AppJobRun) time.Duration {
	grace := time.Duration(spec.CancelGraceSeconds) * time.Second
	if grace <= 0 {
		grace = proto.DefaultAppJobCancelGrace * time.Second
	}
	if w.m.cfg.JobCancelGrace > 0 {
		grace = w.m.cfg.JobCancelGrace
	}
	signaler, ok := driver.(runtime.Signaler)
	if !ok {
		if err := driver.Stop(ctx, name); err != nil && ctx.Err() == nil {
			w.m.log.Warn("job run container stop failed", "job_run", w.id, "err", err)
			return w.m.cfg.JobPoll
		}
		return 0
	}
	if !w.canceling {
		if err := signaler.Signal(ctx, name, "TERM"); err != nil {
			if ctx.Err() == nil {
				w.m.log.Warn("job run SIGTERM failed", "job_run", w.id, "err", err)
			}
			return w.m.cfg.JobPoll
		}
		w.canceling = true
		w.m.log.Info("job run canceled: SIGTERM sent", "job_run", w.id, "grace", grace)
	}
	if exited := w.waitExit(ctx, driver, name, grace); exited || ctx.Err() != nil {
		return 0
	}
	w.m.log.Info("job run still running after its grace: SIGKILL", "job_run", w.id)
	if err := signaler.Signal(ctx, name, "KILL"); err != nil && ctx.Err() == nil {
		w.m.log.Warn("job run SIGKILL failed", "job_run", w.id, "err", err)
	}
	return 0
}

// waitExit polls the container until it no longer runs or wait passes.
func (w *jobWorker) waitExit(ctx context.Context, driver runtime.Driver, name string, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	poll := min(w.m.cfg.JobPoll, wait)
	for {
		st, err := driver.Status(ctx, name)
		if err == nil && (!st.Exists || !st.Running) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(poll):
		}
	}
}

// verdict ends the run from its exited container: exit 0 succeeds, an OOM
// kill or another code fails; a run whose cancel was asked for ends
// canceled.
//
// The job's result file, if it wrote one, goes with the final status, and
// so does its progress file when it changed since it was last sent; its log
// is captured and the container removed (retireContainer).
func (w *jobWorker) verdict(ctx context.Context, driver runtime.Driver, name string, st runtime.Status, canceled bool) {
	code := st.ExitCode
	final := proto.AppJobRunStatus{ID: w.id, ExitCode: &code, ProgressFile: w.lastProgress()}
	final.ResultFile, final.ResultError = w.m.readJobResult(w.id)
	switch {
	case canceled:
		final.State, final.Message = proto.AppJobCanceled, fmt.Sprintf("canceled; the job exited with code %d", code)
	case st.OOMKilled:
		final.State, final.Code = proto.AppJobFailed, proto.ErrorAppJobOOMKilled
		final.Message = fmt.Sprintf("the job was killed for running out of memory (code %d)", code)
	case code == 0:
		final.State = proto.AppJobSucceeded
	default:
		final.State, final.Code, final.Message = proto.AppJobFailed, proto.ErrorAppJobExited, fmt.Sprintf("the job exited with code %d", code)
	}
	w.retireContainer(ctx, driver, name, &final)
	w.endWith(final)
}

// end reports the run's final state and lets its cards go.
func (w *jobWorker) end(state string, exitCode *int, code, message string) {
	w.endWith(proto.AppJobRunStatus{ID: w.id, State: state, ExitCode: exitCode, Code: code, Message: message})
}

// endWith reports final, a final state, and lets the run's cards go.
func (w *jobWorker) endWith(final proto.AppJobRunStatus) {
	w.m.jobs.mu.Lock()
	w.ended = true
	w.m.jobs.mu.Unlock()
	w.closeJobEndpoint()
	w.report(final)
}

// report sends st, unless it repeats the last one (a running container is
// looked at every JobPoll).
func (w *jobWorker) report(st proto.AppJobRunStatus) {
	if st.State != proto.AppJobPulling && st.ProgressFile == nil && w.last != nil && w.last.State == st.State && w.last.Code == st.Code {
		return
	}
	copied := st
	w.last = &copied
	w.m.cfg.ReportJob(st)
}

// settleDone handles a run the server has ended: nothing is started for it,
// and a container that still runs is stopped (the server already counts its
// cards free). An exited container is kept for its logs.
func (w *jobWorker) settleDone(ctx context.Context, spec proto.AppJobRun) time.Duration {
	w.m.jobs.mu.Lock()
	w.ended = true
	w.m.jobs.mu.Unlock()
	driver := w.m.driver()
	if driver == nil {
		return -1
	}
	name := w.containerFor(spec)
	st, err := driver.Status(ctx, name)
	if err != nil {
		return w.m.cfg.JobPoll
	}
	w.closeJobEndpoint()
	if st.Exists && st.Running {
		spec.Cancel = true
		return w.cancel(ctx, driver, name, spec)
	}
	if st.Exists {
		// Ended on the server: keep its log, not its container.
		w.retireContainer(ctx, driver, name, nil)
	}
	return -1
}

// remove deletes the run's container (stopping it first if it still runs)
// and its marker; false means it has to be retried.
func (w *jobWorker) remove(ctx context.Context, spec proto.AppJobRun) bool {
	w.m.jobs.mu.Lock()
	w.ended = true
	w.m.jobs.mu.Unlock()
	driver := w.m.driver()
	if driver == nil {
		return false
	}
	name := w.containerFor(spec)
	st, err := driver.Status(ctx, name)
	if err != nil {
		w.m.log.Warn("job run removal pending", "job_run", w.id, "err", err)
		return false
	}
	if st.Exists {
		if st.Running {
			if err := driver.Stop(ctx, name); err != nil {
				w.m.log.Warn("job run container stop failed; removing it forcibly", "job_run", w.id, "err", err)
			}
		}
		if err := driver.Remove(ctx, name); err != nil {
			w.m.log.Warn("job run removal pending", "job_run", w.id, "err", err)
			return false
		}
	}
	w.closeJobEndpoint()
	w.m.dropJobMarker(w.id)
	w.m.dropJobResult(w.id)
	w.m.dropJobFiles(w.id)
	return true
}
