package computecontainers

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

// A commit leaves out what lies in the paths an image declares as volumes:
// other cards must not cost the user those files, and the volumes go with the
// compute container.
func TestTheVolumesOfAnImageFollowARebindAndGoWithTheComputeContainer(t *testing.T) {
	h := newHarness(t)
	h.d.declared = []string{"/var/lib/db"}
	spec := h.stopped(t)
	volume := ""
	h.d.with(func() {
		volume = h.d.containers[ccName].volumes["/var/lib/db"]
		h.d.volumes[volume]["table"] = "rows"
	})
	// The container goes and the new one cannot be made; the agent restarts.
	h.setFail("run", errors.New("daemon gone"))
	spec = rebound(spec, 2, 0)
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerStart)
	h.setFail("run", nil)
	h.restart()
	h.sync(spec)
	h.rec.wait(t, "rebound", onBinding(2))
	h.d.with(func() {
		if got := h.d.containers[ccName].volumes["/var/lib/db"]; got != volume || h.d.volumes[got]["table"] != "rows" {
			t.Errorf("volume %q with %v, want %q with the rows", got, h.d.volumes[got], volume)
		}
	})
	spec.Desired = proto.ComputeContainerDesiredDeleted
	h.apply(spec)
	h.rec.wait(t, "removed", func(st proto.ComputeContainerStatus) bool { return st.Removed })
	h.d.with(func() {
		if len(h.d.volumes) != 0 {
			t.Errorf("volumes left behind: %v", h.d.volumes)
		}
	})
}

func TestARebindThatCannotSeeTheVolumesKeepsTheContainer(t *testing.T) {
	h := newHarness(t)
	spec := h.stopped(t)
	h.setFail("inspect", errors.New("daemon busy"))
	h.apply(rebound(spec, 2, 0))
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerRebind)
	if h.file("/root/notes.txt") != "hello" || h.d.count("remove") != 0 {
		t.Fatal("the container was removed")
	}
}

// With its record gone and no answer from the runtime, a container could be
// of any generation. It holds the user's files: it is not replaced.
func TestAContainerThatCannotBeIdentifiedIsLeftAlone(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	h.m.Close()
	if err := os.Remove(filepath.Join(h.cfg.StateDir, "compute_containers", ccID+".json")); err != nil {
		t.Fatal(err)
	}
	h.setFail("inspect", errors.New("daemon busy"))
	h.restart()
	h.sync(spec)
	asked := h.d.count("inspect")
	eventually(t, "asked again", func() bool { return h.d.count("inspect") > asked+2 })
	if !h.has() || h.d.count("remove") != 0 {
		t.Fatal("the container was removed")
	}
	h.rec.reset()
	h.setFail("inspect", nil)
	h.rec.state(t, proto.ComputeContainerRunning, "")
}

// A save asked for between the two containers of a rebind is answered: an
// unanswered one would keep the compute container from ever starting again.
func TestASaveBetweenTwoContainersIsAnswered(t *testing.T) {
	h := newHarness(t)
	spec := h.stopped(t)
	h.setFail("run", errors.New("daemon gone"))
	spec = rebound(spec, 2, 0)
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerStart)
	h.setFail("run", nil)
	spec.Desired, spec.Created = proto.ComputeContainerDesiredStopped, true
	h.apply(asking(spec, 1, 0))
	if got := h.outcome(t, 1); got.State != proto.ComputeContainerSnapshotFailed {
		t.Fatalf("outcome = %+v", got)
	}
	spec.Desired = proto.ComputeContainerDesiredRunning
	h.apply(asking(spec, 1, 0))
	h.rec.wait(t, "running", onBinding(2))
	if h.file("/root/notes.txt") != "hello" {
		t.Fatal("files lost")
	}
}
