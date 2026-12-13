package apps

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// workspaceStatsEvery is how often a running workspace's CPU and memory are
// sampled and reported.
var workspaceStatsEvery = 60 * time.Second

// workspaceWorker looks after one workspace's container, one step at a
// time.
type workspaceWorker struct {
	m    *Manager
	id   string
	kick chan struct{}

	// Guarded by m.workspaces.mu.
	spec          proto.AppWorkspace
	known         bool
	fresh         bool // the body changed: a failure held to is let go
	resend        bool // report the last status again (a new connection)
	dropped       bool // no longer listed: the worker ends
	failed        bool // failed and holding to it until the body changes
	restart       bool // a new start came while the container may still run: stop it first
	cancelAttempt context.CancelFunc

	// Owned by the worker goroutine.
	last      *proto.AppWorkspaceStatus
	ran       bool // the container ran under this worker since its last start
	statsAt   time.Time
	snapshots *proto.AppWorkspaceSnapshotStatus // the last snapshot outcome, resent with every status
}

func (w *workspaceWorker) wake() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

type workspaceAttempt struct {
	ctx     context.Context
	cancel  context.CancelFunc
	spec    proto.AppWorkspace
	fresh   bool
	resend  bool
	dropped bool
	failed  bool
	restart bool
}

func (w *workspaceWorker) take() workspaceAttempt {
	w.m.workspaces.mu.Lock()
	defer w.m.workspaces.mu.Unlock()
	ctx, cancel := context.WithCancel(w.m.ctx)
	if w.fresh {
		w.failed = false
	}
	a := workspaceAttempt{ctx: ctx, cancel: cancel, spec: w.spec, fresh: w.fresh, resend: w.resend, dropped: w.dropped, failed: w.failed,
		restart: w.restart}
	w.fresh, w.resend = false, false
	w.cancelAttempt = cancel
	return a
}

func (w *workspaceWorker) run() {
	for {
		a := w.take()
		if a.dropped {
			a.cancel()
			return
		}
		if a.resend && w.last != nil {
			w.m.reportWorkspace(*w.last)
		}
		if a.fresh {
			w.ran = false
		}
		wait := time.Duration(-1)
		if !a.failed {
			wait = w.step(a.ctx, a.spec, a.restart)
		}
		a.cancel()
		if !w.sleep(wait) {
			return
		}
	}
}

func (w *workspaceWorker) sleep(wait time.Duration) bool {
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

// workspaceFailure is a step that failed with a code of its own.
type workspaceFailure struct {
	code, message string
}

func (f *workspaceFailure) Error() string { return f.code + ": " + f.message }

// restarted clears a pending restart once the container was stopped or
// started for the body's start.
func (w *workspaceWorker) restarted(spec proto.AppWorkspace) {
	w.m.workspaces.mu.Lock()
	if w.spec.Start == spec.Start {
		w.restart = false
	}
	w.m.workspaces.mu.Unlock()
}

// step brings the container one step toward the body and returns how long
// to wait before the next (negative: until something changes). restart:
// the body is a new start while the container may still run from the one
// before, which is stopped first.
func (w *workspaceWorker) step(ctx context.Context, spec proto.AppWorkspace, restart bool) time.Duration {
	driver := w.m.driver()
	if spec.Desired == proto.WorkspaceDesiredDeleted {
		return w.remove(ctx, driver, spec)
	}
	if !runsContainers(driver) {
		return w.fail(spec, proto.ErrorAppRuntimeUnsupported, "this node's runtime cannot run workspace containers")
	}
	if _, ok := driver.(runtime.ContainerStarter); !ok {
		return w.fail(spec, proto.ErrorAppRuntimeUnsupported, "this node's runtime cannot start a stopped container again")
	}
	if len(spec.Ports) > 0 && !runtime.RunsWorkspaces(driver) {
		return w.fail(spec, proto.ErrorWorkspacePortsUnsupported, "this node's runtime cannot publish a container's ports")
	}
	name := WorkspaceContainerName(w.id)
	st, err := driver.Status(ctx, name)
	if err != nil {
		if ctx.Err() == nil {
			w.m.log.Warn("workspace container check failed", "workspace", w.id, "err", err)
		}
		return w.m.cfg.JobPoll
	}
	mk := w.m.readWorkspaceMarker(w.id)
	if !st.Exists {
		return w.absent(ctx, driver, spec, mk)
	}
	gen, binding := w.identity(ctx, driver, name, mk)
	if gen < spec.Generation {
		// A recreate: the old container and its writable layer go.
		if err := w.discard(ctx, driver, name, mk); err != nil {
			w.m.log.Warn("workspace recreate: removal pending", "workspace", w.id, "err", err)
			return w.m.cfg.BackoffBase
		}
		return 0
	}
	if done, wait := w.snapshotIfAsked(ctx, driver, name, spec, st, mk, gen, binding); done {
		return wait
	}
	if restart && (spec.Desired != proto.WorkspaceDesiredRunning || !st.Running) {
		w.restarted(spec)
	}
	switch spec.Desired {
	case proto.WorkspaceDesiredStopped:
		if st.Running {
			w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceStopping}, gen, binding)
			if err := driver.Stop(ctx, name); err != nil {
				if ctx.Err() == nil {
					w.m.log.Warn("workspace stop failed", "workspace", w.id, "err", err)
				}
				return w.m.cfg.BackoffBase
			}
		}
		w.ran = false
		w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceStopped}, gen, binding)
		return -1
	}
	// Desired running.
	if binding != spec.Binding {
		if st.Running {
			if err := driver.Stop(ctx, name); err != nil {
				return w.m.cfg.BackoffBase
			}
		}
		return w.after(spec, w.rebind(ctx, driver, name, spec, mk))
	}
	if st.Running && restart {
		// A stop and a start merged into one body: the start is honoured
		// as a restart, files kept.
		w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceStarting, Message: "restarting the workspace's container"}, gen, binding)
		if err := driver.Stop(ctx, name); err != nil {
			if ctx.Err() == nil {
				w.m.log.Warn("workspace restart: stop failed", "workspace", w.id, "err", err)
			}
			return w.m.cfg.BackoffBase
		}
		w.restarted(spec)
		w.ran = false
		return 0
	}
	if st.Running {
		w.ran = true
		w.report(spec, w.withStats(ctx, driver, name, proto.AppWorkspaceStatus{State: proto.WorkspaceRunning}), gen, binding)
		return w.m.cfg.JobPoll
	}
	if w.ran {
		// It ran and exited by itself: its files are kept, and it is not
		// started again behind the user's back.
		w.ran = false
		return w.fail(spec, proto.ErrorWorkspaceExited, "the workspace's container exited with code "+strconv.Itoa(st.ExitCode))
	}
	if err := modelsReadable(spec); err != nil {
		return w.after(spec, err)
	}
	w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceStarting}, gen, binding)
	if err := driver.(runtime.ContainerStarter).StartContainer(ctx, name); err != nil {
		if ctx.Err() != nil {
			return 0
		}
		code, message := startFailure(err, proto.ErrorWorkspaceStart)
		return w.fail(spec, code, message)
	}
	w.ran = true
	w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceRunning}, gen, binding)
	return w.m.cfg.JobPoll
}

// absent handles a workspace without a container: one a rebind committed
// is created from its binding image; one that was created is lost; one
// never created is created when it is to run.
func (w *workspaceWorker) absent(ctx context.Context, driver runtime.Driver, spec proto.AppWorkspace, mk workspaceMarker) time.Duration {
	switch {
	case mk.RebindImage != "" && mk.Generation == spec.Generation:
		// A rebind removed the old container but did not create the new
		// one (the agent stopped meanwhile): the files are in the image.
		return w.after(spec, w.createFrom(ctx, driver, spec, mk, mk.RebindImage))
	case spec.Created || (mk.Created && mk.Generation >= spec.Generation):
		return w.fail(spec, proto.ErrorWorkspaceContainerLost, "the workspace's container is gone; it is not created again")
	case spec.Desired == proto.WorkspaceDesiredStopped:
		w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceStopped}, 0, 0)
		return -1
	}
	launch, err := w.pull(ctx, driver, spec)
	if err != nil {
		return w.after(spec, err)
	}
	return w.after(spec, w.createFrom(ctx, driver, spec, workspaceMarker{}, launch))
}

// after turns a step's error into its outcome: nothing to wait for on
// success (the next step reports the state), a failure with its code, a
// retry when the attempt was superseded.
func (w *workspaceWorker) after(spec proto.AppWorkspace, err error) time.Duration {
	if err == nil {
		return 0
	}
	if errors.Is(err, context.Canceled) {
		return 0
	}
	var failure *workspaceFailure
	if errors.As(err, &failure) {
		return w.fail(spec, failure.code, failure.message)
	}
	return w.fail(spec, proto.ErrorWorkspaceStart, err.Error())
}

// identity is the generation and binding of the existing container: its
// labels, or (a runtime without labels) the marker.
func (w *workspaceWorker) identity(ctx context.Context, driver runtime.Driver, name string, mk workspaceMarker) (int64, int64) {
	if inspector, ok := driver.(runtime.WorkloadInspector); ok {
		if in, err := inspector.InspectWorkload(ctx, name); err == nil && in.Labels[LabelWorkspaceGeneration] != "" {
			gen, _ := strconv.ParseInt(in.Labels[LabelWorkspaceGeneration], 10, 64)
			binding, _ := strconv.ParseInt(in.Labels[LabelWorkspaceBinding], 10, 64)
			return gen, binding
		}
	}
	return mk.Generation, mk.Binding
}

// pull makes the workspace's image available and returns the reference to
// launch.
func (w *workspaceWorker) pull(ctx context.Context, driver runtime.Driver, spec proto.AppWorkspace) (string, error) {
	req := pullRequest{ref: spec.Image, candidates: spec.ImagePullCandidates}
	req.opts.LaunchIntent, req.opts.NodeProxy = true, true
	if len(req.candidates) == 0 {
		req.candidates = []proto.ImagePullCandidate{{Ref: spec.Image}}
	}
	launch, err := prepareImage(ctx, w.m.cfg.Puller, driver, req, w.m.log.With("workspace", w.id), func(ev pullEvent) {
		w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspacePulling, Message: ev.message, Progress: ev.fraction,
			BytesDone: ev.done, BytesTotal: ev.total}, 0, 0)
	})
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &workspaceFailure{proto.ErrorAppImagePull, err.Error()}
	}
	return launch, ctx.Err()
}

// createFrom creates (and so starts) the workspace's container from image
// with the body's cards, ports, mounts and environment, recording it in the
// marker before it exists; a workspace that is to stay stopped is stopped
// right after.
func (w *workspaceWorker) createFrom(ctx context.Context, driver runtime.Driver, spec proto.AppWorkspace, prev workspaceMarker, image string) error {
	ws, err := w.workload(spec, image, driver, prev.GrantEnv)
	if err != nil {
		return err
	}
	mk := workspaceMarker{Generation: spec.Generation, Binding: spec.Binding, Created: true, Image: image,
		GrantEnv: grantEnvKeys(ws, spec), SnapshotSeq: prev.SnapshotSeq}
	if prev.RebindImage != "" {
		mk.RebindImage = prev.RebindImage // kept until the container exists
	}
	if err := w.m.writeWorkspaceMarker(w.id, mk); err != nil {
		// Without the marker a restarted agent could not tell a container
		// that vanished from one never made.
		code, message := startFailure(err, proto.ErrorWorkspaceStart)
		return &workspaceFailure{code, "record the workspace's container: " + message}
	}
	w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceStarting}, 0, 0)
	if _, err := driver.Run(ctx, ws); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		code, message := startFailure(err, proto.ErrorWorkspaceStart)
		return &workspaceFailure{code, message}
	}
	mk.RebindImage = ""
	if err := w.m.writeWorkspaceMarker(w.id, mk); err != nil {
		w.m.log.Warn("workspace marker not updated", "workspace", w.id, "err", err)
	}
	w.restarted(spec) // a container just created is the start's own
	w.ran = true
	if spec.Desired == proto.WorkspaceDesiredStopped {
		if err := driver.Stop(ctx, ws.Name); err != nil && ctx.Err() == nil {
			w.m.log.Warn("workspace stop after create failed", "workspace", w.id, "err", err)
		}
		w.ran = false
	}
	return nil
}

// rebind changes the cards of the stopped container: its writable layer is
// committed to the binding image, the container removed and created again
// from that image with the new cards; the previous binding image goes. A
// commit that fails keeps the container as it was.
func (w *workspaceWorker) rebind(ctx context.Context, driver runtime.Driver, name string, spec proto.AppWorkspace, mk workspaceMarker) error {
	committer, ok := driver.(runtime.Committer)
	if !ok {
		return &workspaceFailure{proto.ErrorWorkspaceRebind, "this node's runtime cannot commit a container to change its cards"}
	}
	w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceStarting, Message: "changing the workspace's cards"}, 0, 0)
	image := proto.WorkspaceBindingImage(w.id, spec.Binding)
	if err := committer.Commit(ctx, name, image, false); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &workspaceFailure{proto.ErrorWorkspaceRebind, err.Error()}
	}
	previous := mk.Image
	mk.RebindImage = image
	if err := w.m.writeWorkspaceMarker(w.id, mk); err != nil {
		return &workspaceFailure{proto.ErrorWorkspaceRebind, "record the binding image: " + err.Error()}
	}
	if err := driver.Remove(ctx, name); err != nil {
		return &workspaceFailure{proto.ErrorWorkspaceRebind, "remove the old container: " + err.Error()}
	}
	if err := w.createFrom(ctx, driver, spec, mk, image); err != nil {
		return err
	}
	if previous != image && isBindingImage(w.id, previous) {
		w.m.removeImage(ctx, driver, previous)
	}
	return nil
}

// discard removes the container and the binding images of the workspace
// (a recreate or a delete) and forgets the marker's container.
func (w *workspaceWorker) discard(ctx context.Context, driver runtime.Driver, name string, mk workspaceMarker) error {
	if err := driver.Stop(ctx, name); err != nil {
		w.m.log.Warn("workspace container stop failed; removing it forcibly", "workspace", w.id, "err", err)
	}
	if err := driver.Remove(ctx, name); err != nil {
		return err
	}
	for _, image := range []string{mk.Image, mk.RebindImage} {
		if isBindingImage(w.id, image) {
			w.m.removeImage(ctx, driver, image)
		}
	}
	mk.Created, mk.Image, mk.RebindImage, mk.GrantEnv = false, "", "", nil
	return w.m.writeWorkspaceMarker(w.id, mk)
}

// remove deletes the workspace: its container and binding images, then
// reports Removed.
func (w *workspaceWorker) remove(ctx context.Context, driver runtime.Driver, spec proto.AppWorkspace) time.Duration {
	if driver == nil {
		return w.m.cfg.BackoffBase
	}
	name := WorkspaceContainerName(w.id)
	st, err := driver.Status(ctx, name)
	if err != nil {
		return w.m.cfg.BackoffBase
	}
	mk := w.m.readWorkspaceMarker(w.id)
	if st.Exists {
		w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceDeleting}, 0, 0)
		if err := w.discard(ctx, driver, name, mk); err != nil {
			w.m.log.Warn("workspace removal pending", "workspace", w.id, "err", err)
			return w.m.cfg.BackoffBase
		}
	} else if isBindingImage(w.id, mk.RebindImage) {
		w.m.removeImage(ctx, driver, mk.RebindImage)
	}
	w.m.dropWorkspaceMarker(w.id)
	w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceDeleting, Removed: true}, 0, 0)
	return -1
}

// fail reports a failure and holds to it until the body changes.
func (w *workspaceWorker) fail(spec proto.AppWorkspace, code, message string) time.Duration {
	w.m.workspaces.mu.Lock()
	w.failed = true
	w.m.workspaces.mu.Unlock()
	w.report(spec, proto.AppWorkspaceStatus{State: proto.WorkspaceFailed, Code: code, Message: message}, 0, 0)
	return -1
}

// report sends st for the workspace with the container's generation and
// binding (the body's when 0: no container was seen) and the last snapshot outcome, unless it
// repeats the last report (a running container is looked at every
// JobPoll).
func (w *workspaceWorker) report(spec proto.AppWorkspace, st proto.AppWorkspaceStatus, gen, binding int64) {
	st.ID = w.id
	// A report with the container's own generation is one of a container
	// the step saw.
	st.Container = gen != 0
	if gen == 0 {
		gen, binding = spec.Generation, spec.Binding
	}
	st.Generation, st.Binding, st.Start = gen, binding, spec.Start
	if st.Snapshot == nil && w.snapshots != nil {
		copied := *w.snapshots
		st.Snapshot = &copied
	}
	if l := w.last; l != nil && st.State != proto.WorkspacePulling && st.CPUPercent == nil && l.State == st.State &&
		l.Code == st.Code && l.Generation == st.Generation && l.Binding == st.Binding && l.Start == st.Start && l.Container == st.Container && l.Removed == st.Removed &&
		sameSnapshot(l.Snapshot, st.Snapshot) {
		return
	}
	copied := st
	w.last = &copied
	w.m.reportWorkspace(st)
}

func sameSnapshot(a, b *proto.AppWorkspaceSnapshotStatus) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// withStats adds the container's CPU and memory to st at most once every
// workspaceStatsEvery, when the runtime reports them.
func (w *workspaceWorker) withStats(ctx context.Context, driver runtime.Driver, name string, st proto.AppWorkspaceStatus) proto.AppWorkspaceStatus {
	statser, ok := driver.(runtime.ContainerStatser)
	if !ok || time.Since(w.statsAt) < workspaceStatsEvery {
		return st
	}
	w.statsAt = time.Now()
	cpu, mem, err := statser.ContainerStats(ctx, name)
	if err != nil {
		return st
	}
	st.CPUPercent, st.MemoryBytes = &cpu, &mem
	return st
}

func (m *Manager) reportWorkspace(st proto.AppWorkspaceStatus) {
	if m.cfg.ReportWorkspace != nil {
		m.cfg.ReportWorkspace(st)
	}
}

// isBindingImage reports whether image is one of workspace id's binding
// images (proto.WorkspaceBindingImage), the only images the agent removes.
func isBindingImage(id, image string) bool {
	prefix := proto.WorkspaceBindingRepository + ":" + id + "-b"
	return len(image) > len(prefix) && image[:len(prefix)] == prefix
}

// removeImage deletes a local image the agent made, when the runtime can.
func (m *Manager) removeImage(ctx context.Context, driver runtime.Driver, image string) {
	remover, ok := driver.(runtime.ImageRemover)
	if !ok {
		return
	}
	if err := remover.RemoveImage(ctx, image); err != nil {
		m.log.Warn("workspace image not removed", "image", image, "err", fmt.Sprint(err))
	}
}
