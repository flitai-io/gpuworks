package computecontainers

import (
	"context"
	"fmt"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Snapshots (proto.ComputeContainerSnapshot): the compute container's container
// is committed to a node-local image once per Seq. The mounts are never in it
// (a commit captures the writable layer only). The image may not exceed
// MaxBytes: checked before (the writable layer plus the image it runs) and
// after (the image's size), and an image over the cap is removed.

// takeAndRecord takes the snapshot the body asks for (snapshotDue) and keeps
// its outcome. A superseded attempt records nothing: the next step takes it
// up again.
func (w *worker) takeAndRecord(ctx context.Context, driver runtime.Driver, name string, spec proto.ComputeContainer, st runtime.Status,
	mk marker, gen, binding int64) {
	snap := spec.Snapshot
	w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerSnapshotting,
		Snapshot: &proto.ComputeContainerSnapshotStatus{Seq: snap.Seq, State: proto.ComputeContainerSnapshotRunning, Ref: snap.Ref}}, gen, binding)
	outcome := w.takeSnapshot(ctx, driver, name, snap, st, mk.Image)
	if ctx.Err() != nil {
		return
	}
	outcome.Seq, outcome.Ref = snap.Seq, snap.Ref
	mk.Snapshot = &outcome
	if err := w.m.writeMarker(w.id, mk); err != nil {
		w.m.log.Warn("compute container snapshot not recorded", "compute_container", w.id, "err", err)
	}
	w.snapshot = &outcome
}

func (w *worker) takeSnapshot(ctx context.Context, driver runtime.Driver, name string, snap *proto.ComputeContainerSnapshot, st runtime.Status,
	image string) proto.ComputeContainerSnapshotStatus {
	failed := func(code, message string) proto.ComputeContainerSnapshotStatus {
		return proto.ComputeContainerSnapshotStatus{State: proto.ComputeContainerSnapshotFailed, Code: code, Message: boundMessage(message)}
	}
	tooLarge := func(size int64, message string) proto.ComputeContainerSnapshotStatus {
		out := failed(proto.ErrorComputeContainerSnapshotTooLarge, fmt.Sprintf(message, size, snap.MaxBytes))
		out.SizeBytes = size
		return out
	}
	committer, ok := driver.(runtime.Committer)
	if !ok {
		return failed(proto.ErrorComputeContainerSnapshotUnsupported, "this node's runtime cannot commit a container to an image")
	}
	before, knownBefore := w.m.snapshotSizeBefore(ctx, driver, name, image)
	if knownBefore && snap.MaxBytes > 0 && before > snap.MaxBytes {
		return tooLarge(before, "the snapshot would be %d bytes, more than %d")
	}
	if err := committer.Commit(ctx, name, snap.Ref, st.Running); err != nil {
		return failed(proto.ErrorComputeContainerSnapshotFailed, err.Error())
	}
	id, size, known := imageIDSize(ctx, driver, snap.Ref)
	if !known {
		// The runtime reports no size for the image: the cap is held to the
		// size found before the commit; with none known it cannot be held,
		// and the image goes.
		if !knownBefore {
			removeImage(context.WithoutCancel(ctx), driver, snap.Ref, w.m.log)
			return failed(proto.ErrorComputeContainerSnapshotFailed,
				"the runtime reports no size for the container or the image; the size cap cannot be checked, and the image was removed")
		}
		size = before
	}
	if snap.MaxBytes > 0 && size > snap.MaxBytes {
		removeImage(context.WithoutCancel(ctx), driver, snap.Ref, w.m.log)
		return tooLarge(size, "the snapshot is %d bytes, more than %d; it was removed")
	}
	return proto.ComputeContainerSnapshotStatus{State: proto.ComputeContainerSnapshotSucceeded, ImageID: id, SizeBytes: size}
}

// snapshotSizeBefore is the writable layer's size plus the size of the image
// the container runs, when the runtime reports both: the layer alone would
// hold a cap to a fraction of the snapshot.
func (m *Manager) snapshotSizeBefore(ctx context.Context, driver runtime.Driver, name, image string) (int64, bool) {
	sizer, ok := driver.(runtime.ContainerSizer)
	if !ok {
		return 0, false
	}
	layer, err := sizer.WritableLayerSize(ctx, name)
	if err != nil {
		m.log.Warn("compute container writable layer size unknown", "container", name, "err", err)
		return 0, false
	}
	_, base, known := imageIDSize(ctx, driver, image)
	return layer + base, known
}

// imageIDSize is an image's ID and size as the runtime reports them, and
// whether it reported the size.
func imageIDSize(ctx context.Context, driver runtime.Driver, ref string) (string, int64, bool) {
	var id string
	if inspector, ok := driver.(runtime.ImageInspector); ok {
		in, err := inspector.InspectImage(ctx, ref)
		if err != nil {
			return "", 0, false
		}
		if in.RuntimeSizeBytes != nil {
			return in.ID, *in.RuntimeSizeBytes, true
		}
		id = in.ID
	}
	if sizer, ok := driver.(runtime.ImageSizer); ok {
		if size, err := sizer.ImageSize(ctx, ref); err == nil {
			return id, size, true
		}
	}
	return id, 0, false
}
