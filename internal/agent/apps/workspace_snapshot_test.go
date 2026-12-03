package apps

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

func snapshotDone(seq int64) func(proto.AppWorkspaceStatus) bool {
	return func(st proto.AppWorkspaceStatus) bool {
		return st.Snapshot != nil && st.Snapshot.Seq == seq && st.Snapshot.State != proto.WorkspaceSnapshotRunning
	}
}

// stoppedWorkspace runs a workspace, writes a file into it and stops it.
func stoppedWorkspace(t *testing.T, w *wsHarness) proto.AppWorkspace {
	t.Helper()
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.ws.write(wsName, "/root/notes.txt", "hello")
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceStopped, "")
	return spec
}

func TestWorkspaceSnapshotCommitsOnceAndReportsTheImage(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.ws.write(wsName, "/root/notes.txt", "hello")
	ref := proto.WorkspaceSnapshotRef(wsID, 1)
	w.ws.with(func(d *wsDriver) {
		d.layerSize[wsName] = 100
		d.imageSize["example/dev:1"] = 1000
		d.imageSize[ref] = 1100
	})
	spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: ref, MaxBytes: 50 << 30}
	w.apply(spec)
	w.rec.wait(t, "snapshotting", func(st proto.AppWorkspaceStatus) bool { return st.State == proto.WorkspaceSnapshotting })
	st := w.rec.wait(t, "snapshot 1", snapshotDone(1))
	if st.Snapshot.State != proto.WorkspaceSnapshotSucceeded || st.Snapshot.SizeBytes != 1100 || st.Snapshot.ImageID == "" || st.Snapshot.Ref != ref {
		t.Fatalf("snapshot = %+v", st.Snapshot)
	}
	w.rec.wait(t, "running again", func(st proto.AppWorkspaceStatus) bool { return running(st) && st.Snapshot != nil })
	if files := w.ws.imageFiles[ref]; files["/root/notes.txt"] != "hello" {
		t.Fatalf("image files = %v", files)
	}
	// Restarted, with the same body: not committed again.
	w.m.Close()
	w.m = New(w.cfg)
	w.m.ApplyWorkspacesSync(t.Context(), []proto.AppWorkspace{spec})
	w.rec.reset()
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	if n := len(w.ws.commits); n != 1 {
		t.Fatalf("commits = %v", w.ws.commits)
	}
}

func TestWorkspaceSnapshotSizeCap(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		w := newWSHarness(t)
		spec := stoppedWorkspace(t, w)
		w.ws.with(func(d *wsDriver) { d.layerSize[wsName] = 600; d.imageSize["example/dev:1"] = 500 })
		spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: proto.WorkspaceSnapshotRef(wsID, 1), MaxBytes: 1000}
		w.apply(spec)
		st := w.rec.wait(t, "snapshot", snapshotDone(1))
		if st.Snapshot.Code != proto.ErrorWorkspaceSnapshotTooLarge || st.Snapshot.SizeBytes != 1100 {
			t.Fatalf("snapshot = %+v", st.Snapshot)
		}
		if len(w.ws.commits) != 0 {
			t.Fatalf("committed over the cap: %v", w.ws.commits)
		}
	})
	t.Run("after", func(t *testing.T) {
		w := newWSHarness(t)
		spec := stoppedWorkspace(t, w)
		ref := proto.WorkspaceSnapshotRef(wsID, 1)
		// The layer looked small; the image came out larger.
		w.ws.with(func(d *wsDriver) { d.layerSize[wsName] = 10; d.imageSize[ref] = 5000 })
		spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: ref, MaxBytes: 1000}
		w.apply(spec)
		st := w.rec.wait(t, "snapshot", snapshotDone(1))
		if st.Snapshot.Code != proto.ErrorWorkspaceSnapshotTooLarge || !slices.Contains(w.ws.removedImgs, ref) {
			t.Fatalf("snapshot = %+v, removed %v", st.Snapshot, w.ws.removedImgs)
		}
	})
	// A runtime that reports no image size (nerdctl): the cap holds to the
	// size found before the commit; with no size known at all the image goes.
	t.Run("image size unknown", func(t *testing.T) {
		w := newWSHarness(t)
		spec := stoppedWorkspace(t, w)
		ref := proto.WorkspaceSnapshotRef(wsID, 1)
		w.ws.with(func(d *wsDriver) { d.noImageSize = true; d.layerSize[wsName] = 600 })
		spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: ref, MaxBytes: 1000}
		w.apply(spec)
		st := w.rec.wait(t, "snapshot", snapshotDone(1))
		if st.Snapshot.State != proto.WorkspaceSnapshotSucceeded || st.Snapshot.SizeBytes != 600 {
			t.Fatalf("snapshot = %+v", st.Snapshot)
		}
	})
	t.Run("no size known", func(t *testing.T) {
		w := newWSHarness(t)
		spec := stoppedWorkspace(t, w)
		ref := proto.WorkspaceSnapshotRef(wsID, 1)
		w.ws.with(func(d *wsDriver) { d.noImageSize = true; d.sizeErr = errors.New("no size") })
		spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: ref, MaxBytes: 1000}
		w.apply(spec)
		st := w.rec.wait(t, "snapshot", snapshotDone(1))
		if st.Snapshot.Code != proto.ErrorWorkspaceSnapshotFailed || !slices.Contains(w.ws.removedImgs, ref) {
			t.Fatalf("snapshot = %+v, removed %v", st.Snapshot, w.ws.removedImgs)
		}
	})
}

func TestWorkspaceSnapshotFailures(t *testing.T) {
	t.Run("commit", func(t *testing.T) {
		w := newWSHarness(t)
		spec := stoppedWorkspace(t, w)
		w.ws.with(func(d *wsDriver) { d.commitErr = errors.New("Error response from daemon: no space left on device") })
		spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: "r:1"}
		w.apply(spec)
		st := w.rec.wait(t, "snapshot", snapshotDone(1))
		if st.Snapshot.Code != proto.ErrorWorkspaceSnapshotFailed {
			t.Fatalf("snapshot = %+v", st.Snapshot)
		}
		w.rec.wait(t, "stopped again", func(st proto.AppWorkspaceStatus) bool {
			return st.State == proto.WorkspaceStopped && st.Snapshot != nil
		})
	})
	t.Run("runtime without commit", func(t *testing.T) {
		w := newWSHarness(t)
		spec := stoppedWorkspace(t, w)
		noCommit := struct {
			runtime.Driver
			runtime.ContainerStarter
			runtime.PortPublisher
		}{w.ws, w.ws, w.ws}
		w.cfg.Driver = func() runtime.Driver { return noCommit }
		w.m.Close()
		w.m = New(w.cfg)
		spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: "r:1"}
		w.apply(spec)
		st := w.rec.wait(t, "snapshot", snapshotDone(1))
		if st.Snapshot.Code != proto.ErrorWorkspaceSnapshotUnsupported {
			t.Fatalf("snapshot = %+v", st.Snapshot)
		}
	})
	t.Run("exclude while running", func(t *testing.T) {
		w := newWSHarness(t)
		spec := w.spec()
		w.apply(spec)
		w.rec.waitState(t, proto.WorkspaceRunning, "")
		spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: "r:1", Exclude: []string{"/root/.cache"}}
		w.apply(spec)
		st := w.rec.wait(t, "snapshot", snapshotDone(1))
		if st.Snapshot.Code != proto.ErrorWorkspaceSnapshotExcludeUnsupported {
			t.Fatalf("snapshot = %+v", st.Snapshot)
		}
	})
	t.Run("exclude without a layer directory", func(t *testing.T) {
		w := newWSHarness(t)
		spec := stoppedWorkspace(t, w)
		w.ws.with(func(d *wsDriver) { d.noDir = true })
		spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: "r:1", Exclude: []string{"/root/.cache"}}
		w.apply(spec)
		st := w.rec.wait(t, "snapshot", snapshotDone(1))
		if st.Snapshot.Code != proto.ErrorWorkspaceSnapshotExcludeUnsupported {
			t.Fatalf("snapshot = %+v", st.Snapshot)
		}
	})
}

// layerWith makes a writable layer directory holding paths.
func layerWith(t *testing.T, paths ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "diff")
	for _, p := range paths {
		full := filepath.Join(dir, filepath.FromSlash(p))
		mustMkdir(t, filepath.Dir(full))
		if err := os.WriteFile(full, []byte(p), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestWorkspaceSnapshotExcludeMovesPathsAsideAndBack(t *testing.T) {
	for _, fail := range []bool{false, true} {
		w := newWSHarness(t)
		spec := stoppedWorkspace(t, w)
		dir := layerWith(t, "root/.cache/pip/big.whl", "root/keep.txt")
		var seenDuringCommit []bool
		w.ws.with(func(d *wsDriver) {
			d.layerDir[wsName] = dir
			d.onCommit = func(string, string) {
				_, cacheErr := os.Stat(filepath.Join(dir, "root/.cache"))
				_, keepErr := os.Stat(filepath.Join(dir, "root/keep.txt"))
				seenDuringCommit = []bool{cacheErr == nil, keepErr == nil}
			}
			if fail {
				d.commitErr = errors.New("commit failed")
			}
		})
		spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: "r:1", Exclude: []string{"/root/.cache", "/not/there"}}
		w.apply(spec)
		st := w.rec.wait(t, "snapshot", snapshotDone(1))
		if fail != (st.Snapshot.State == proto.WorkspaceSnapshotFailed) {
			t.Fatalf("fail=%t snapshot = %+v", fail, st.Snapshot)
		}
		if !slices.Equal(seenDuringCommit, []bool{false, true}) {
			t.Fatalf("during the commit (cache, keep) present = %v", seenDuringCommit)
		}
		if _, err := os.Stat(filepath.Join(dir, "root/.cache/pip/big.whl")); err != nil {
			t.Fatalf("fail=%t: excluded path not moved back: %v", fail, err)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "gpuworks-exclude-1")); !os.IsNotExist(err) {
			t.Fatalf("aside directory left: %v", err)
		}
	}
}

func TestMoveAsideRefusesALinkedParent(t *testing.T) {
	dir := layerWith(t, "real/file")
	if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := moveAside(dir, 7, []string{"/link/file"}); err == nil {
		t.Fatal("an exclude path through a link was moved")
	}
	if _, err := os.Stat(filepath.Join(dir, "real/file")); err != nil {
		t.Fatal("the file behind the link moved")
	}
	if _, err := moveAside(dir, 8, []string{"relative"}); err == nil {
		t.Fatal("a relative exclude path was accepted")
	}
}
