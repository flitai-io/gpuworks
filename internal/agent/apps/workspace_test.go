package apps

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

var wsName = WorkspaceContainerName(wsID)

func running(st proto.AppWorkspaceStatus) bool { return st.State == proto.WorkspaceRunning }

func TestWorkspaceIsCreatedOnceWithItsEnvPortsAndCards(t *testing.T) {
	w := newWSHarness(t)
	w.apply(w.spec())
	st := w.rec.waitState(t, proto.WorkspaceRunning, "")
	if st.Generation != 1 || st.Binding != 1 {
		t.Fatalf("running status = %+v", st)
	}
	if n := w.driver.runCount(); n != 1 {
		t.Fatalf("runs = %d", n)
	}
	ws := w.driver.lastRun()
	if ws.Name != wsName || ws.HostNetwork || ws.Privileged {
		t.Fatalf("workload = %+v", ws)
	}
	for k, v := range map[string]string{
		"GPUWORKS_WORKSPACE_ID": wsID, "GPUWORKS_WORKSPACE_NAME": "alice-dev", "GPUWORKS_GPU_INDEXES": "1,3",
		"GPUWORKS_PORT_SSH": "28301", "GPUWORKS_PORT_JUPYTER_LAB": "28302", "JUPYTER_TOKEN": "t", "TZ": "Asia/Shanghai",
	} {
		if ws.Env[k] != v {
			t.Fatalf("env %s = %q, want %q (%v)", k, ws.Env[k], v, ws.Env)
		}
	}
	if len(ws.PortBindings) != 2 || ws.PortBindings[0].HostPort != 28301 || ws.PortBindings[0].Port != 22 {
		t.Fatalf("bindings = %+v", ws.PortBindings)
	}
	if ws.User != "1000:1000" || ws.WorkingDir != "/data" || ws.ShmBytes != 1<<30 {
		t.Fatalf("user/workdir/shm = %q %q %d", ws.User, ws.WorkingDir, ws.ShmBytes)
	}
	if ws.Labels[LabelWorkspace] != wsID || ws.Labels[LabelWorkspaceGeneration] != "1" || ws.Labels[LabelWorkspaceBinding] != "1" {
		t.Fatalf("labels = %v", ws.Labels)
	}
	if w.grantCount() != 1 || !slices.Equal(ws.GPUIndexes, []int{1, 3}) {
		t.Fatalf("grants = %v", w.grants)
	}
	if len(ws.Mounts) != 1 || ws.Mounts[0].Target != "/data" {
		t.Fatalf("mounts = %+v", ws.Mounts)
	}
	idents, _ := w.m.JobCards()
	if !slices.Equal(idents, []string{"GPU-b", "GPU-d"}) {
		t.Fatalf("cards = %v", idents)
	}
	// Re-applying the same body does not create it again.
	w.apply(w.spec())
	w.m.ApplyWorkspacesSync(t.Context(), []proto.AppWorkspace{w.spec()})
	eventually(t, "resent status", func() bool { return len(w.rec.snapshot()) > 2 })
	if n := w.driver.runCount(); n != 1 {
		t.Fatalf("runs after re-apply = %d", n)
	}
}

func TestWorkspaceStopKeepsTheWritableLayerAndStartResumesIt(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.ws.write(wsName, "/root/notes.txt", "hello")

	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceStopped, "")
	if !w.driver.has(wsName) {
		t.Fatal("stop removed the container")
	}
	if idents, _ := w.m.JobCards(); len(idents) != 0 {
		t.Fatalf("stopped cards = %v", idents)
	}

	w.rec.reset()
	spec.Desired = proto.WorkspaceDesiredRunning
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	if got, ok := w.ws.file(wsName, "/root/notes.txt"); !ok || got != "hello" {
		t.Fatalf("file after stop/start = %q %t", got, ok)
	}
	if n := w.driver.runCount(); n != 1 {
		t.Fatalf("runs = %d: start created the container again", n)
	}
	if len(w.ws.starts) != 1 {
		t.Fatalf("starts = %v", w.ws.starts)
	}
}

func TestWorkspaceRecreateDiscardsTheWritableLayer(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.ws.write(wsName, "/root/notes.txt", "hello")
	spec.Generation = 2
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	w.rec.wait(t, "stopped gen 2", func(st proto.AppWorkspaceStatus) bool {
		return st.State == proto.WorkspaceStopped && st.Generation == 2
	})
	if w.driver.has(wsName) {
		t.Fatal("a stopped recreate keeps the old container")
	}
	spec.Desired = proto.WorkspaceDesiredRunning
	w.apply(spec)
	w.rec.wait(t, "running gen 2", func(st proto.AppWorkspaceStatus) bool { return running(st) && st.Generation == 2 })
	if _, ok := w.ws.file(wsName, "/root/notes.txt"); ok {
		t.Fatal("the file survived a recreate")
	}
	if w.driver.lastRun().Labels[LabelWorkspaceGeneration] != "2" {
		t.Fatalf("labels = %v", w.driver.lastRun().Labels)
	}
}

func TestWorkspaceRebindCommitsAndKeepsTheFiles(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.ws.write(wsName, "/root/notes.txt", "hello")
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceStopped, "")

	// Started again without cards: binding 2.
	w.rec.reset()
	spec.Desired, spec.Binding, spec.GPUIndexes, spec.GPUIdents = proto.WorkspaceDesiredRunning, 2, nil, nil
	w.apply(spec)
	w.rec.wait(t, "running binding 2", func(st proto.AppWorkspaceStatus) bool { return running(st) && st.Binding == 2 })
	image := proto.WorkspaceBindingImage(wsID, 2)
	if got, ok := w.ws.file(wsName, "/root/notes.txt"); !ok || got != "hello" {
		t.Fatalf("file after rebind = %q %t", got, ok)
	}
	last := w.driver.lastRun()
	if last.Image != image || len(last.GPUIndexes) != 0 || last.Env["GPUWORKS_GPU_INDEXES"] != "" {
		t.Fatalf("rebound workload = %+v", last)
	}
	// The committed image carries the old grant's variable: it is blanked.
	if v, set := last.Env["NVIDIA_VISIBLE_DEVICES"]; !set || v != "" {
		t.Fatalf("stale grant variable = %q %t", v, set)
	}
	if w.grantCount() != 1 {
		t.Fatalf("grants = %v (none expected for a start without cards)", w.grants)
	}

	// A second rebind removes the first binding image.
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceStopped, "")
	spec.Desired, spec.Binding, spec.GPUIndexes = proto.WorkspaceDesiredRunning, 3, []int{0}
	w.apply(spec)
	w.rec.wait(t, "running binding 3", func(st proto.AppWorkspaceStatus) bool { return running(st) && st.Binding == 3 })
	if !slices.Contains(w.ws.removedImgs, image) {
		t.Fatalf("removed images = %v", w.ws.removedImgs)
	}
	if got, _ := w.ws.file(wsName, "/root/notes.txt"); got != "hello" {
		t.Fatal("file lost on the second rebind")
	}
}

func TestWorkspaceRebindCommitFailureKeepsTheContainer(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceStopped, "")
	w.ws.with(func(d *wsDriver) { d.commitErr = errors.New("Error response from daemon: no space left on device") })
	spec.Desired, spec.Binding = proto.WorkspaceDesiredRunning, 2
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceRebind)
	if !w.driver.has(wsName) {
		t.Fatal("a failed rebind removed the container")
	}
}

func TestWorkspaceRebindResumesAfterAnAgentRestart(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.ws.write(wsName, "/root/notes.txt", "hello")
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceStopped, "")
	// The agent dies after the commit and the removal, before the create:
	// the marker names the binding image and the container is gone.
	image := proto.WorkspaceBindingImage(wsID, 2)
	w.ws.with(func(d *wsDriver) { d.runErr = errors.New("agent killed") })
	spec.Desired, spec.Binding = proto.WorkspaceDesiredRunning, 2
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceStart)
	w.m.Close()
	if w.driver.has(wsName) {
		t.Fatal("the old container should be gone")
	}
	w.ws.with(func(d *wsDriver) { d.runErr = nil })

	w.m = New(w.cfg)
	w.m.ApplyWorkspacesSync(t.Context(), []proto.AppWorkspace{spec})
	w.rec.wait(t, "running binding 2 after restart", func(st proto.AppWorkspaceStatus) bool { return running(st) && st.Binding == 2 })
	if w.driver.lastRun().Image != image {
		t.Fatalf("created from %q", w.driver.lastRun().Image)
	}
	if got, _ := w.ws.file(wsName, "/root/notes.txt"); got != "hello" {
		t.Fatal("file lost across a restart mid-rebind")
	}
}

func TestWorkspaceIsAdoptedAfterAnAgentRestart(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.m.Close()
	w.rec.reset()
	w.m = New(w.cfg)
	spec.Created = true
	w.m.ApplyWorkspacesSync(t.Context(), []proto.AppWorkspace{spec})
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	if n := w.driver.runCount(); n != 1 {
		t.Fatalf("runs = %d: adoption created a container", n)
	}
}

func TestWorkspaceContainerLostIsNeverRecreated(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.driver.set(func(d *fakeDriver) { delete(d.containers, wsName) })
	w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceContainerLost)
	if n := w.driver.runCount(); n != 1 {
		t.Fatalf("runs = %d: a lost container was recreated", n)
	}
	// A restarted agent with only the marker, and a server body saying
	// Created, both refuse too.
	w.m.Close()
	w.rec.reset()
	w.m = New(w.cfg)
	w.m.ApplyWorkspacesSync(t.Context(), []proto.AppWorkspace{spec})
	w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceContainerLost)
	w.m.Close()
	w.m = New(w.cfg)
	w.m.dropWorkspaceMarker(wsID)
	spec.Created = true
	w.rec.reset()
	w.m.ApplyWorkspacesSync(t.Context(), []proto.AppWorkspace{spec})
	w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceContainerLost)
	if n := w.driver.runCount(); n != 1 {
		t.Fatalf("runs = %d", n)
	}
}

func TestWorkspaceThatExitsFailsAndIsNotRestarted(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.driver.exit(wsName, 3)
	st := w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceExited)
	if !strings.Contains(st.Message, "3") {
		t.Fatalf("message = %q", st.Message)
	}
	if len(w.ws.starts) != 0 {
		t.Fatalf("restarted behind the user's back: %v", w.ws.starts)
	}
	if idents, _ := w.m.JobCards(); len(idents) != 0 {
		t.Fatalf("a failed workspace's cards = %v", idents)
	}
	// The server stops it (releasing the cards) and starts it again.
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceStopped, "")
	w.rec.reset()
	spec.Desired = proto.WorkspaceDesiredRunning
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
}

func TestWorkspaceStartFailuresAreCoded(t *testing.T) {
	t.Run("device grant", func(t *testing.T) {
		w := newWSHarness(t)
		w.grantErr = errors.New("no such card")
		w.apply(w.spec())
		w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceDevices)
		if w.driver.runCount() != 0 {
			t.Fatal("ran without its cards")
		}
	})
	t.Run("run", func(t *testing.T) {
		w := newWSHarness(t)
		w.ws.with(func(d *wsDriver) {
			d.runErr = errors.New("docker: Error response from daemon: port is already allocated")
		})
		w.apply(w.spec())
		w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceStart)
	})
	t.Run("start", func(t *testing.T) {
		w := newWSHarness(t)
		spec := w.spec()
		w.apply(spec)
		w.rec.waitState(t, proto.WorkspaceRunning, "")
		spec.Desired = proto.WorkspaceDesiredStopped
		w.apply(spec)
		w.rec.waitState(t, proto.WorkspaceStopped, "")
		w.ws.with(func(d *wsDriver) { d.startErr = errors.New("Error response from daemon: cannot start") })
		spec.Desired = proto.WorkspaceDesiredRunning
		w.apply(spec)
		w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceStart)
	})
	t.Run("pull", func(t *testing.T) {
		w := newWSHarness(t)
		spec := w.spec()
		spec.Image = "example/missing:1"
		w.driver.set(func(d *fakeDriver) { d.pullErr["example/missing:1"] = errors.New("manifest unknown") })
		w.apply(spec)
		w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorAppImagePull)
	})
	t.Run("mount", func(t *testing.T) {
		w := newWSHarness(t)
		spec := w.spec()
		spec.Mounts = []proto.AppMount{{StorageID: 9, Rel: "shared", Target: "/shared"}}
		w.apply(spec)
		w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorAppMount)
	})
	t.Run("runtime without start", func(t *testing.T) {
		w := newWSHarness(t)
		plain := w.driver
		w.cfg.Driver = func() runtime.Driver { return plain }
		w.m.Close()
		w.m = New(w.cfg)
		w.apply(w.spec())
		w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorAppRuntimeUnsupported)
	})
}

func TestWorkspaceWithoutCardsGetsNoGrant(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	spec.GPUIndexes, spec.GPUIdents = nil, nil
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	if w.grantCount() != 0 {
		t.Fatalf("grants = %v", w.grants)
	}
	if ws := w.driver.lastRun(); ws.Env["GPUWORKS_GPU_INDEXES"] != "" || len(ws.GPUIndexes) != 0 {
		t.Fatalf("workload = %+v", ws)
	}
}

func TestWorkspaceGrantedStorageMountRefusesSymlinks(t *testing.T) {
	w := newWSHarness(t)
	mustMkdir(t, filepath.Join(w.storage, "shared", "datasets"))
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(w.storage, "shared", "escape")); err != nil {
		t.Fatal(err)
	}
	spec := w.spec()
	spec.Mounts = []proto.AppMount{{StorageID: 2, Rel: "shared/datasets", Target: "/datasets", ReadOnly: true}}
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	m := w.driver.lastRun().Mounts
	if len(m) != 1 || !strings.HasSuffix(m[0].Source, filepath.Join("shared", "datasets")) || !m[0].ReadOnly {
		t.Fatalf("mounts = %+v", m)
	}

	w2 := newWSHarness(t)
	if err := os.Symlink(outside, filepath.Join(w2.storage, "escape")); err != nil {
		t.Fatal(err)
	}
	spec = w2.spec()
	spec.Mounts = []proto.AppMount{{StorageID: 2, Rel: "escape", Target: "/x"}}
	w2.apply(spec)
	st := w2.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorAppMount)
	if !strings.Contains(st.Message, "symbolic link") {
		t.Fatalf("message = %q", st.Message)
	}
}

// A granted mount never binds what the platform keeps on a storage - the
// root, its metadata directory with other apps' data, the names beside
// model directories - nor climbs out with "..", nor reaches the metadata
// directory through a symbolic link, whatever the body says.
func TestWorkspaceGrantedStorageMountRefusesReservedPaths(t *testing.T) {
	for _, tc := range []struct{ rel, want string }{
		{"", "kept by the platform"},
		{".gpuworks/apps/other/app-1", "kept by the platform"},
		{"shared/.gpuworks", "kept by the platform"},
		{"Qwen/.Qwen3.gpuworks-sync-1", "kept by the platform"},
		{"shared/../.gpuworks", ".."},
		{"shared/link/apps", "symbolic link"},
	} {
		w := newWSHarness(t)
		mustMkdir(t, filepath.Join(w.storage, ".gpuworks", "apps", "other", "app-1"))
		mustMkdir(t, filepath.Join(w.storage, "shared", ".gpuworks"))
		mustMkdir(t, filepath.Join(w.storage, "Qwen", ".Qwen3.gpuworks-sync-1"))
		if err := os.Symlink(filepath.Join(w.storage, ".gpuworks"), filepath.Join(w.storage, "shared", "link")); err != nil {
			t.Fatal(err)
		}
		spec := w.spec()
		spec.Mounts = []proto.AppMount{{StorageID: 2, Rel: tc.rel, Target: "/x"}}
		w.apply(spec)
		st := w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorAppMount)
		if !strings.Contains(st.Message, tc.want) {
			t.Errorf("%q: message = %q, want %q", tc.rel, st.Message, tc.want)
		}
		if n := w.driver.runCount(); n != 0 {
			t.Errorf("%q: %d containers were created", tc.rel, n)
		}
	}
}

func TestWorkspaceDeleteRemovesContainerAndBindingImages(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceStopped, "")
	spec.Desired, spec.Binding = proto.WorkspaceDesiredRunning, 2
	w.apply(spec)
	w.rec.wait(t, "rebound", func(st proto.AppWorkspaceStatus) bool { return running(st) && st.Binding == 2 })
	spec.Desired = proto.WorkspaceDesiredDeleted
	w.apply(spec)
	w.rec.wait(t, "removed", func(st proto.AppWorkspaceStatus) bool { return st.Removed })
	if w.driver.has(wsName) {
		t.Fatal("container kept")
	}
	if !slices.Contains(w.ws.removedImgs, proto.WorkspaceBindingImage(wsID, 2)) {
		t.Fatalf("removed images = %v", w.ws.removedImgs)
	}
	if _, err := os.Stat(w.m.workspaceMarkerPath(wsID)); !os.IsNotExist(err) {
		t.Fatalf("marker kept: %v", err)
	}
}

func TestWorkspaceLogsAndOrphanSweepLeaveWorkspacesAlone(t *testing.T) {
	w := newWSHarness(t)
	w.apply(w.spec())
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.driver.set(func(d *fakeDriver) { d.logText = map[string]string{wsName: "jupyter started\n"} })
	var b strings.Builder
	if err := w.m.StreamLogs(t.Context(), wsID, false, &b); err != nil || b.String() != "jupyter started\n" {
		t.Fatalf("logs = %q %v", b.String(), err)
	}
	// A workspace container nobody lists any more (another one too).
	w.driver.set(func(d *fakeDriver) { d.extraList = []string{"gwws-ws-ffffffffffff"} })
	w.m.ApplyWorkspacesSync(t.Context(), nil)
	if err := w.m.CleanupOrphans(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := w.m.cleanupJobOrphans(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !w.driver.has(wsName) || slices.Contains(w.driver.removed, "gwws-ws-ffffffffffff") {
		t.Fatalf("orphan sweeps removed a workspace container: %v", w.driver.removed)
	}
}

func TestWorkspaceCapabilities(t *testing.T) {
	w := newWSHarness(t)
	caps := w.m.Capabilities()
	if !slices.Contains(caps, proto.CapAppWorkspaces) || !slices.Contains(caps, proto.CapAppWorkspaceSnapshots) {
		t.Fatalf("caps = %v", caps)
	}
	plain := newHarness(t, func(c *Config) {
		c.GrantDevices = func(*runtime.WorkloadSpec, []int) error { return nil }
		c.ReportWorkspace = func(proto.AppWorkspaceStatus) {}
	})
	if slices.Contains(plain.m.Capabilities(), proto.CapAppWorkspaces) {
		t.Fatal("a runtime that cannot start a stopped container offers workspaces")
	}
}
