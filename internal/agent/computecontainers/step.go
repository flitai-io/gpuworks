package computecontainers

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// step brings the container one step toward the body and returns how long to
// wait before the next (negative: until something changes). restart: the body
// is a new start while the container may still run from the one before.
func (w *worker) step(ctx context.Context, spec proto.ComputeContainer, restart bool) time.Duration {
	mk, err := w.recover(spec)
	if err != nil {
		return w.fail(spec, proto.ErrorComputeContainerStart, err.Error())
	}
	driver := w.m.cfg.Driver()
	if spec.Desired == proto.ComputeContainerDesiredDeleted {
		return w.remove(ctx, driver, spec, mk)
	}
	if !runtime.RunsComputeContainers(driver) {
		return w.fail(spec, proto.ErrorComputeContainerRuntimeUnsupported, "this node's runtime cannot run compute containers")
	}
	st, err := driver.Status(ctx, ContainerName(w.id))
	if err != nil {
		if ctx.Err() == nil {
			w.m.log.Warn("compute container check failed", "compute_container", w.id, "err", err)
		}
		return w.m.cfg.Poll
	}
	if !st.Exists {
		w.setExists(false)
		return w.absent(ctx, driver, spec, mk)
	}
	return w.existing(ctx, driver, spec, mk, st, restart)
}

// recover reads the marker; a delete needs none.
func (w *worker) recover(spec proto.ComputeContainer) (marker, error) {
	mk, err := w.m.readMarker(w.id)
	if err != nil {
		if spec.Desired == proto.ComputeContainerDesiredDeleted {
			return marker{}, nil
		}
		return mk, fmt.Errorf("the compute container's record cannot be read: %w", err)
	}
	if w.snapshot == nil {
		w.snapshot = mk.Snapshot
	}
	return mk, nil
}

// existing carries out what decideExisting says for the container.
func (w *worker) existing(ctx context.Context, driver runtime.Driver, spec proto.ComputeContainer, mk marker, st runtime.Status, restart bool) time.Duration {
	name := ContainerName(w.id)
	gen, binding := w.identity(ctx, driver, name, mk)
	if gen == 0 {
		// Neither the container nor the marker says which it is. Taken for an
		// old one it would be removed, and the user's files with it.
		w.m.log.Warn("compute container not identified; left alone", "compute_container", w.id)
		return w.m.cfg.Backoff
	}
	next := decideExisting(spec, observed{running: st.Running, ran: w.ran, restart: restart, generation: gen, binding: binding})
	if next == actRecreate {
		if err := w.discard(ctx, driver, name, &mk); err != nil {
			w.m.log.Warn("compute container recreate: removal pending", "compute_container", w.id, "err", err)
			return w.m.cfg.Backoff
		}
		return 0
	}
	w.observe(ctx, driver, spec, &mk, st, gen, binding)
	if snapshotDue(spec, mk.Snapshot, w.snapshot) {
		w.takeAndRecord(ctx, driver, name, spec, st, mk, gen, binding)
		return 0
	}
	if restart && (spec.Desired != proto.ComputeContainerDesiredRunning || !st.Running) {
		w.restarted(spec)
	}
	if !st.Running {
		w.cpu, w.memory = nil, nil
		w.forgetProgram()
	}
	switch next {
	case actStop:
		w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerStopping}, gen, binding)
		if !w.stop(ctx, driver, name) {
			return w.m.cfg.Backoff
		}
		fallthrough
	case actReportStopped:
		w.ran = false
		w.closeStopped(ctx, spec)
		w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerStopped}, gen, binding)
		return -1
	case actRebind:
		if st.Running && !w.stop(ctx, driver, name) {
			return w.m.cfg.Backoff
		}
		return w.after(spec, w.rebind(ctx, driver, name, spec, mk))
	case actRestart:
		w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerStarting, Message: "restarting the compute container's container"}, gen, binding)
		if !w.stop(ctx, driver, name) {
			return w.m.cfg.Backoff
		}
		w.restarted(spec)
		w.ran = false
		return 0
	case actWatch:
		w.ran = true
		w.sample(ctx, driver, name)
		w.watchProgram(ctx, driver, name)
		w.showLimits(ctx, driver, name)
		w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerRunning}, gen, binding)
		return w.m.cfg.Poll
	case actEnded:
		w.ran = false
		if st.OOMKilled {
			return w.fail(spec, proto.ErrorComputeContainerOOM, "the compute container's container was killed at its memory limit")
		}
		return w.fail(spec, proto.ErrorComputeContainerExited, "the compute container's container exited with code "+strconv.Itoa(st.ExitCode))
	}
	return w.after(spec, w.start(ctx, driver, name, spec, mk, gen, binding))
}

// observe takes note of a container that stays: the marker, the cards it
// holds while it runs and the volume's limit.
func (w *worker) observe(ctx context.Context, driver runtime.Driver, spec proto.ComputeContainer, mk *marker, st runtime.Status, gen, binding int64) {
	w.adopt(ctx, driver, spec, mk, gen, binding)
	w.setExists(true)
	w.setBound(mk.Sources)
	if st.Running {
		w.hold(&cardSet{idents: mk.GPUIdents, indexes: mk.GPUIndexes})
	} else {
		w.hold(nil)
	}
	w.limitVolume(ctx, spec)
}

func (w *worker) stop(ctx context.Context, driver runtime.Driver, name string) bool {
	if err := driver.Stop(ctx, name); err != nil {
		if ctx.Err() == nil {
			w.m.log.Warn("compute container stop failed", "compute_container", w.id, "err", err)
		}
		return false
	}
	w.hold(nil)
	w.forgetProgram()
	return true
}

// closeStopped closes the data volume of a stopped container; one that will not
// close stays open until the next start or the delete.
func (w *worker) closeStopped(ctx context.Context, spec proto.ComputeContainer) {
	if err := w.m.closeVolume(ctx, spec); err != nil && ctx.Err() == nil {
		w.m.log.Warn("data volume of a stopped compute container stays open", "compute_container", w.id, "err", err)
	}
}

// start starts the stopped container again.
func (w *worker) start(ctx context.Context, driver runtime.Driver, name string, spec proto.ComputeContainer, mk marker, gen, binding int64) error {
	if err := checkLimits(spec); err != nil {
		return err
	}
	// The runtime resolves the bound paths again at a start: check them again.
	if _, err := w.m.mounts(ctx, spec, mk.Image); err != nil {
		return err
	}
	w.m.writeAccess(w.id)
	if _, err := w.m.guest.path(); err != nil {
		return &failure{proto.ErrorComputeContainerMount, "write the program that runs in the container: " + err.Error()}
	}
	w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerStarting}, gen, binding)
	if err := w.m.ensureNetworkFor(ctx, driver, spec); err != nil {
		return err
	}
	if err := driver.(runtime.ContainerStarter).StartContainer(ctx, name); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		w.m.forgetNetwork()
		return &failure{proto.ErrorComputeContainerStart, err.Error()}
	}
	w.m.refilter(ctx)
	w.ran = true
	w.hold(&cardSet{idents: mk.GPUIdents, indexes: mk.GPUIndexes})
	w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerRunning}, gen, binding)
	return nil
}

// restarted clears a pending restart once the container was stopped or
// started for the body's start.
func (w *worker) restarted(spec proto.ComputeContainer) {
	w.m.mu.Lock()
	if w.spec.Start == spec.Start {
		w.restart = false
	}
	w.m.mu.Unlock()
}

// identity is the generation and binding of the existing container: its
// labels, or (no inspection) the marker; 0 when neither tells.
func (w *worker) identity(ctx context.Context, driver runtime.Driver, name string, mk marker) (int64, int64) {
	if inspector, ok := driver.(runtime.WorkloadInspector); ok {
		if in, err := inspector.InspectWorkload(ctx, name); err == nil && in.Labels[LabelGeneration] != "" {
			gen, _ := strconv.ParseInt(in.Labels[LabelGeneration], 10, 64)
			binding, _ := strconv.ParseInt(in.Labels[LabelBinding], 10, 64)
			return gen, binding
		}
	}
	return mk.Generation, mk.Binding
}

// adopt records an existing container the marker does not yet know as
// created, and drops a binding image a rebind committed but no longer needs:
// were the container lost later, it would be created from stale files.
func (w *worker) adopt(ctx context.Context, driver runtime.Driver, spec proto.ComputeContainer, mk *marker, gen, binding int64) {
	stale := mk.RebindImage != "" && binding == spec.Binding
	if mk.Created && !stale && mk.Generation == gen && mk.Binding == binding {
		return
	}
	if mk.Binding != binding || mk.Generation != gen {
		mk.GPUIndexes, mk.GPUIdents = nil, nil
	}
	if !mk.Creating && !mk.Created && binding == spec.Binding {
		mk.GPUIndexes, mk.GPUIdents = spec.GPUIndexes, spec.GPUIdents
	}
	mk.Generation, mk.Binding, mk.Created, mk.Creating = gen, binding, true, false
	if stale {
		mk.RebindImage = ""
		w.m.dropBindingImages(ctx, driver, mk, mk.Image)
	}
	if err := w.m.writeMarker(w.id, *mk); err != nil {
		w.m.log.Warn("compute container marker not updated", "compute_container", w.id, "err", err)
	}
}

// absent carries out what decideAbsent says for a compute container without a
// container.
func (w *worker) absent(ctx context.Context, driver runtime.Driver, spec proto.ComputeContainer, mk marker) time.Duration {
	next := decideAbsent(spec, mk)
	if next == actCreateFromRebind {
		return w.after(spec, w.create(ctx, driver, spec, mk, mk.RebindImage))
	}
	if err := w.settleAbsent(ctx, driver, spec, &mk); err != nil {
		return w.fail(spec, proto.ErrorComputeContainerStart, "record the compute container's container: "+err.Error())
	}
	switch {
	case next == actReportStopped:
		w.closeStopped(ctx, spec)
	}
	switch {
	case next == actReportStopped && mk.RebindImage != "" && mk.Generation == spec.Generation:
		// The files are in the image: the compute container keeps its container's
		// identity.
		w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerStopped}, mk.Generation, mk.Binding)
		return -1
	case next == actLost:
		return w.fail(spec, proto.ErrorComputeContainerLost, "the compute container's container is gone; it is not created again")
	}
	if next == actReportStopped {
		w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerStopped}, 0, 0)
		return -1
	}
	if err := checkLimits(spec); err != nil {
		return w.after(spec, err)
	}
	image, err := w.pull(ctx, driver, spec)
	if err != nil {
		return w.after(spec, err)
	}
	if spec.Prepare {
		w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerPrepared}, 0, 0)
		return -1
	}
	mk.GrantEnv = nil
	return w.after(spec, w.create(ctx, driver, spec, mk, image))
}

// settleAbsent drops the binding images and volumes of a generation that is over, and
// answers a snapshot that has no container to be taken of.
func (w *worker) settleAbsent(ctx context.Context, driver runtime.Driver, spec proto.ComputeContainer, mk *marker) error {
	changed := false
	if mk.Generation < spec.Generation && len(mk.BindingImages)+len(mk.Volumes) > 0 {
		mk.RebindImage = ""
		w.m.dropVolumes(ctx, driver, mk)
		w.m.dropBindingImages(ctx, driver, mk, "")
		changed = true
	}
	if snapshotDue(spec, w.snapshot) {
		w.snapshot = &proto.ComputeContainerSnapshotStatus{Seq: spec.Snapshot.Seq, Ref: spec.Snapshot.Ref, State: proto.ComputeContainerSnapshotFailed,
			Code: proto.ErrorComputeContainerSnapshotFailed, Message: "the compute container has no container to snapshot"}
		mk.Snapshot, changed = w.snapshot, true
	}
	if !changed {
		return nil
	}
	return w.m.writeMarker(w.id, *mk)
}

// whileFailed serves what a failed compute container still does: a snapshot asked of
// it, reported with the failure it holds to.
func (w *worker) whileFailed(ctx context.Context, spec proto.ComputeContainer, f failure) time.Duration {
	driver := w.m.cfg.Driver()
	mk, err := w.m.readMarker(w.id)
	if err == nil && spec.Desired != proto.ComputeContainerDesiredDeleted && runtime.RunsComputeContainers(driver) {
		name := ContainerName(w.id)
		if st, err := driver.Status(ctx, name); err == nil && st.Exists && snapshotDue(spec, mk.Snapshot, w.snapshot) {
			gen, binding := w.identity(ctx, driver, name, mk)
			w.takeAndRecord(ctx, driver, name, spec, st, mk, gen, binding)
		}
	}
	// Sizes, isolation and the snapshot may have changed.
	if w.last != nil {
		gen, binding := w.seen()
		w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerFailed, Code: f.code, Message: f.message}, gen, binding)
	}
	return -1
}
