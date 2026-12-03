package apps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Snapshots (proto.AppWorkspaceSnapshot): the workspace's container is
// committed to a node-local image once per Seq. The mounts are never in it
// (a commit captures the writable layer only); exclude paths are moved
// aside inside the writable layer's directory of a stopped container for
// the commit and moved back after it, whatever happened. The image may not
// exceed MaxBytes: checked before (the writable layer plus the image it
// runs) and after (the image's size), and an image over the cap is removed.

// snapshotIfAsked takes the snapshot the body asks for, if it was not taken
// yet; done says the step ends here (with wait).
func (w *workspaceWorker) snapshotIfAsked(ctx context.Context, driver runtime.Driver, name string, spec proto.AppWorkspace, st runtime.Status,
	mk workspaceMarker, gen, binding int64) (bool, time.Duration) {
	snap := spec.Snapshot
	if snap == nil || snap.Seq <= mk.SnapshotSeq {
		return false, 0
	}
	state := proto.AppWorkspaceStatus{State: proto.WorkspaceSnapshotting,
		Snapshot: &proto.AppWorkspaceSnapshotStatus{Seq: snap.Seq, State: proto.WorkspaceSnapshotRunning, Ref: snap.Ref}}
	w.report(spec, state, gen, binding)
	outcome := w.snapshot(ctx, driver, name, snap, st, mk)
	if ctx.Err() != nil {
		return true, 0 // superseded: the next step takes it up again
	}
	outcome.Seq, outcome.Ref = snap.Seq, snap.Ref
	mk.SnapshotSeq = snap.Seq
	if err := w.m.writeWorkspaceMarker(w.id, mk); err != nil {
		w.m.log.Warn("workspace snapshot not recorded", "workspace", w.id, "err", err)
	}
	w.snapshots = &outcome
	return true, 0
}

func (w *workspaceWorker) snapshot(ctx context.Context, driver runtime.Driver, name string, snap *proto.AppWorkspaceSnapshot, st runtime.Status,
	mk workspaceMarker) proto.AppWorkspaceSnapshotStatus {
	failed := func(code, message string) proto.AppWorkspaceSnapshotStatus {
		return proto.AppWorkspaceSnapshotStatus{State: proto.WorkspaceSnapshotFailed, Code: code, Message: message}
	}
	committer, ok := driver.(runtime.Committer)
	if !ok {
		return failed(proto.ErrorWorkspaceSnapshotUnsupported, "this node's runtime cannot commit a container to an image")
	}
	var layerDir string
	if len(snap.Exclude) > 0 {
		if st.Running {
			return failed(proto.ErrorWorkspaceSnapshotExcludeUnsupported, "exclude paths need a stopped workspace (reason running)")
		}
		direr, ok := driver.(runtime.WritableLayerDirer)
		if !ok {
			return failed(proto.ErrorWorkspaceSnapshotExcludeUnsupported, "this node's runtime does not expose the writable layer (reason runtime)")
		}
		dir, err := direr.WritableLayerDir(ctx, name)
		if err != nil {
			return failed(proto.ErrorWorkspaceSnapshotExcludeUnsupported, err.Error()+" (reason runtime)")
		}
		layerDir = dir
	}
	before, knownBefore := w.m.snapshotSizeBefore(ctx, driver, name, mk.Image)
	if size := before; knownBefore && snap.MaxBytes > 0 && size > snap.MaxBytes {
		return proto.AppWorkspaceSnapshotStatus{State: proto.WorkspaceSnapshotFailed, Code: proto.ErrorWorkspaceSnapshotTooLarge,
			SizeBytes: size, Message: fmt.Sprintf("the snapshot would be %d bytes, more than %d", size, snap.MaxBytes)}
	}
	restore := func() error { return nil }
	if layerDir != "" {
		var err error
		if restore, err = moveAside(layerDir, snap.Seq, snap.Exclude); err != nil {
			return failed(proto.ErrorWorkspaceSnapshotFailed, "set exclude paths aside: "+err.Error())
		}
	}
	err := committer.Commit(ctx, name, snap.Ref, st.Running)
	if rerr := restore(); rerr != nil {
		w.m.log.Error("workspace exclude paths not moved back", "workspace", w.id, "err", rerr)
		err = errors.Join(err, rerr)
	}
	if err != nil {
		return failed(proto.ErrorWorkspaceSnapshotFailed, err.Error())
	}
	id, size, known := imageIDSize(ctx, driver, snap.Ref)
	if !known {
		// The runtime reports no size for the image (nerdctl): the cap is
		// held to the size found before the commit; with none known it
		// cannot be held at all, and the image goes.
		if !knownBefore {
			w.m.removeImage(context.WithoutCancel(ctx), driver, snap.Ref)
			return failed(proto.ErrorWorkspaceSnapshotFailed, "the runtime reports no size for the container or the image; the size cap cannot be checked, and the image was removed")
		}
		size = before
	}
	if snap.MaxBytes > 0 && size > snap.MaxBytes {
		w.m.removeImage(context.WithoutCancel(ctx), driver, snap.Ref)
		return proto.AppWorkspaceSnapshotStatus{State: proto.WorkspaceSnapshotFailed, Code: proto.ErrorWorkspaceSnapshotTooLarge,
			SizeBytes: size, Message: fmt.Sprintf("the snapshot is %d bytes, more than %d; it was removed", size, snap.MaxBytes)}
	}
	return proto.AppWorkspaceSnapshotStatus{State: proto.WorkspaceSnapshotSucceeded, ImageID: id, SizeBytes: size}
}

// snapshotSizeBefore is the writable layer's size plus the size of the
// image the container runs, when the runtime reports both.
func (m *Manager) snapshotSizeBefore(ctx context.Context, driver runtime.Driver, name, image string) (int64, bool) {
	sizer, ok := driver.(runtime.ContainerSizer)
	if !ok {
		return 0, false
	}
	layer, err := sizer.WritableLayerSize(ctx, name)
	if err != nil {
		m.log.Warn("workspace writable layer size unknown", "container", name, "err", err)
		return 0, false
	}
	if image == "" {
		return layer, true
	}
	_, base, _ := imageIDSize(ctx, driver, image)
	return layer + base, true
}

// imageIDSize is an image's ID and size as the runtime reports them, and
// whether it reported the size (nerdctl's inspection has none).
func imageIDSize(ctx context.Context, driver runtime.Driver, ref string) (string, int64, bool) {
	inspector, ok := driver.(runtime.ImageInspector)
	if !ok {
		return "", 0, false
	}
	in, err := inspector.InspectImage(ctx, ref)
	if err != nil {
		return "", 0, false
	}
	if in.RuntimeSizeBytes == nil {
		return in.ID, 0, false
	}
	return in.ID, *in.RuntimeSizeBytes, true
}

// moveAside renames each exclude path that exists in the writable layer
// directory dir into a directory beside dir (the same filesystem, so a
// rename), and returns the function that moves them back. A path must be
// absolute and clean and must not pass through a symbolic link inside the
// layer. On an error the paths already moved are moved back.
func moveAside(dir string, seq int64, exclude []string) (func() error, error) {
	aside := filepath.Join(filepath.Dir(dir), "gpuworks-exclude-"+strconv.FormatInt(seq, 10))
	if err := os.Mkdir(aside, 0o700); err != nil {
		return nil, err
	}
	type moved struct{ from, to string }
	var done []moved
	restore := func() error {
		var errs []error
		for i := len(done) - 1; i >= 0; i-- {
			if err := os.Rename(done[i].to, done[i].from); err != nil {
				errs = append(errs, err)
			}
		}
		if len(errs) == 0 {
			_ = os.Remove(aside)
		}
		return errors.Join(errs...)
	}
	for i, p := range exclude {
		if !path.IsAbs(p) || path.Clean(p) != p || p == "/" {
			return nil, errors.Join(fmt.Errorf("exclude path %q is not a clean absolute path", p), restore())
		}
		from := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(p, "/")))
		if err := noLinkBelow(dir, from); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // nothing of it in the layer
			}
			return nil, errors.Join(err, restore())
		}
		to := filepath.Join(aside, strconv.Itoa(i))
		if err := os.Rename(from, to); err != nil {
			return nil, errors.Join(err, restore())
		}
		done = append(done, moved{from: from, to: to})
	}
	return restore, nil
}

// noLinkBelow checks that target, below dir, exists and that no directory
// between dir and target is a symbolic link (target itself may be one).
func noLinkBelow(dir, target string) error {
	rel, err := filepath.Rel(dir, target)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("%q is not below the writable layer", target)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	cur := dir
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return err
		}
		if i < len(parts)-1 && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%q passes through a symbolic link", target)
		}
	}
	return nil
}
