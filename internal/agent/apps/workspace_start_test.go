package apps

import (
	"os"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

func (w *wsHarness) startsOf() int {
	w.driver.mu.Lock()
	defer w.driver.mu.Unlock()
	return len(w.ws.starts)
}

func (w *wsHarness) stopsOf() int {
	w.driver.mu.Lock()
	defer w.driver.mu.Unlock()
	n := 0
	for _, name := range w.driver.stopped {
		if name == wsName {
			n++
		}
	}
	return n
}

// A failed workspace is held failed until a new start: a body that differs
// only by its Start (the server's stop and start merged into one body, or a
// start of a workspace the node failed while it was to run) runs it again,
// and the reports carry the Start they act on.
func TestWorkspaceNewStartLetsGoOfAFailure(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	spec.Start = 1
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	w.driver.exit(wsName, 3)
	w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceExited)
	// The same body again (a full desired state): still failed.
	w.apply(spec)
	time.Sleep(50 * time.Millisecond)
	if n := w.startsOf(); n != 0 {
		t.Fatalf("the same body started a failed workspace: %d starts", n)
	}
	w.rec.reset()
	spec.Start = 2
	w.apply(spec)
	st := w.rec.waitState(t, proto.WorkspaceRunning, "")
	if st.Start != 2 || !st.Container || w.startsOf() != 1 {
		t.Fatalf("after a new start: %+v, %d starts", st, w.startsOf())
	}
}

// A new start of a workspace whose container still runs (a restart whose
// stop and start the bus merged) stops the container and starts it again;
// the first body an agent gets after it restarted adopts the running
// container and restarts nothing.
func TestWorkspaceNewStartOfARunningContainerRestartsIt(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	spec.Start = 4
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	stops := w.stopsOf()
	w.rec.reset()
	spec.Start = 5
	w.apply(spec)
	w.rec.wait(t, "running after the restart", func(st proto.AppWorkspaceStatus) bool {
		return st.State == proto.WorkspaceRunning && st.Start == 5
	})
	if w.stopsOf() != stops+1 || w.startsOf() != 1 {
		t.Fatalf("restart: %d stops (was %d), %d starts", w.stopsOf(), stops, w.startsOf())
	}

	// An agent restart: the same Start adopts the container.
	w.m.Close()
	w.rec.reset()
	w.m = New(w.cfg)
	spec.Created = true
	w.m.ApplyWorkspacesSync(t.Context(), []proto.AppWorkspace{spec})
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	if w.stopsOf() != stops+1 || w.startsOf() != 1 {
		t.Fatalf("adoption restarted the container: %d stops, %d starts", w.stopsOf(), w.startsOf())
	}
}

// A stopped workspace whose container was never made (or was just
// discarded by a recreate) reports stopped without a container, so the
// server does not take the generation as created; one whose container
// exists says so.
func TestWorkspaceReportsWhetherItsContainerExists(t *testing.T) {
	w := newWSHarness(t)
	spec := w.spec()
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	if st := w.rec.waitState(t, proto.WorkspaceStopped, ""); st.Container {
		t.Fatalf("a never-created workspace reports a container: %+v", st)
	}
	w.rec.reset()
	spec.Desired = proto.WorkspaceDesiredRunning
	w.apply(spec)
	if st := w.rec.waitState(t, proto.WorkspaceRunning, ""); !st.Container {
		t.Fatalf("a running workspace reports no container: %+v", st)
	}
	w.rec.reset()
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	if st := w.rec.waitState(t, proto.WorkspaceStopped, ""); !st.Container {
		t.Fatalf("a stopped container is not reported: %+v", st)
	}
	w.rec.reset()
	spec.Generation++
	w.apply(spec)
	if st := w.rec.wait(t, "the recreate's stopped", func(st proto.AppWorkspaceStatus) bool {
		return st.State == proto.WorkspaceStopped && st.Generation == spec.Generation
	}); st.Container {
		t.Fatalf("a discarded container is reported: %+v", st)
	}
}

// A platform model the workspace mounts must be a directory on the node:
// at the create, and at every start of a container created with it bound
// (the model may have gone since), else the workspace fails with
// WORKSPACE_MODEL_UNAVAILABLE instead of a runtime's mount error.
func TestWorkspaceModelMountMustBeReadable(t *testing.T) {
	w := newWSHarness(t)
	dir := t.TempDir() + "/qwen"
	spec := w.spec()
	spec.ModelMounts = []proto.AppJobModelMount{{Param: "model-0", HostPath: dir, Target: "/models/qwen"}}
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceModelUnavailable)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w.rec.reset()
	spec.Start++
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceRunning, "")
	spec.Desired = proto.WorkspaceDesiredStopped
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceStopped, "")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	w.rec.reset()
	starts := w.startsOf()
	if starts != 0 {
		t.Fatalf("a container created for a start was restarted: %d starts", starts)
	}
	spec.Desired, spec.Start = proto.WorkspaceDesiredRunning, spec.Start+1
	w.apply(spec)
	w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorWorkspaceModelUnavailable)
	if n := w.startsOf(); n != starts {
		t.Fatalf("a container started without its model: %d starts (was %d)", n, starts)
	}
}
