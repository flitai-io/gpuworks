package computecontainers

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

const gib = int64(1) << 30

func (h *harness) diskSpec() proto.ComputeContainer {
	spec := h.spec()
	spec.Mounts[0].Rel = proto.ComputeContainerVolumeRel(volID)
	spec.Mounts[0].Format = proto.ComputeContainerVolumeDisk
	return spec
}

// set applies spec with another desired state and waits for want.
func (h *harness) set(t *testing.T, spec proto.ComputeContainer, desired, want string) {
	t.Helper()
	h.rec.reset()
	spec.Desired = desired
	h.apply(spec)
	h.rec.state(t, want, "")
}

func TestADiskIsAttachedWhileItsContainerRunsAndKeepsItsFiles(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.MeasureTick = 2 * time.Millisecond })
	h.d.imageUID = 1000
	spec := h.diskSpec()
	h.apply(spec)
	if st := h.rec.state(t, proto.ComputeContainerRunning, ""); !st.VolumeQuota {
		t.Fatalf("status = %+v", st)
	}
	at := h.lastRun().Mounts[0].Source
	if strings.HasPrefix(at, h.storage) || !strings.HasPrefix(at, h.cfg.StateDir) || exists(filepath.Join(at, "lost+found")) {
		t.Fatalf("bound %s", at)
	}
	if info, err := os.Stat(at); err != nil || info.Mode().Perm()&0o775 != 0o775 {
		t.Fatalf("the image's user cannot write: %v %v", info, err)
	}
	h.rec.wait(t, "the size", func(st proto.ComputeContainerStatus) bool { return st.VolumeBytes != nil && *st.VolumeBytes == 4096 })
	dir := h.volumePath(proto.ComputeContainerVolumeRel(volID))
	if got := h.m.BoundDirs(true); !slices.Contains(got, dir) {
		t.Fatalf("the storage in use = %v", got)
	}
	if err := os.WriteFile(filepath.Join(at, "notes"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}

	h.set(t, spec, proto.ComputeContainerDesiredStopped, proto.ComputeContainerStopped)
	h.disks.with(func() {
		if len(h.disks.attached)+len(h.disks.held) != 0 {
			t.Fatalf("stopped: attached %v, held %v", h.disks.attached, h.disks.held)
		}
	})
	spec.Mounts = slices.Clone(spec.Mounts)
	spec.Mounts[0].LimitBytes = 2 * gib
	h.set(t, spec, proto.ComputeContainerDesiredRunning, proto.ComputeContainerRunning)
	if readFile(filepath.Join(at, "notes")) != "mine" {
		t.Fatal("the files are gone after a stop and a start")
	}
	h.disks.with(func() {
		if got := h.disks.sizes[filepath.Join(dir, diskImage)]; got != 2*gib {
			t.Fatalf("size = %d", got)
		}
	})
}

func TestARunningDiskGrowsAndAFailedGrowthIsTriedAgain(t *testing.T) {
	h := newHarness(t)
	spec := h.diskSpec()
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	h.disks.with(func() { h.disks.fail["attach"] = errors.New("losetup: busy") })
	tries := func() (n int) {
		h.disks.with(func() {
			for _, c := range h.disks.calls {
				if c == "attach" {
					n++
				}
			}
		})
		return n
	}
	before := tries()
	spec.Mounts = slices.Clone(spec.Mounts)
	spec.Mounts[0].LimitBytes = 3 * gib
	h.apply(spec)
	eventually(t, "another try", func() bool { return tries() > before+2 })
	h.disks.with(func() { delete(h.disks.fail, "attach") })
	eventually(t, "the new size", func() bool {
		var size int64
		h.disks.with(func() {
			size = h.disks.sizes[filepath.Join(h.volumePath(proto.ComputeContainerVolumeRel(volID)), diskImage)]
		})
		return size == 3*gib
	})
	if h.runCount() != 1 {
		t.Fatalf("runs = %d", h.runCount())
	}
}

func TestADiskThatCannotBeAttachedFailsTheStart(t *testing.T) {
	h := newHarness(t)
	h.disks.fail["attach"] = errors.New("attached on host \"two\"")
	h.apply(h.diskSpec())
	st := h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerMount)
	if !strings.Contains(st.Message, "two") || h.runCount() != 0 {
		t.Fatalf("%+v, runs %d", st, h.runCount())
	}
}

// The delete is not reported before the disk is detached: the server may give
// the volume to another node from then on.
func TestADeleteWaitsForItsDisk(t *testing.T) {
	h := newHarness(t)
	spec := h.diskSpec()
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	h.disks.with(func() { h.disks.fail["detach"] = errors.New("target is busy") })
	spec.Desired = proto.ComputeContainerDesiredDeleted
	h.apply(spec)
	eventually(t, "detaching", func() (tried bool) {
		h.disks.with(func() { tried = slices.Contains(h.disks.calls, "detach") })
		return tried
	})
	time.Sleep(20 * time.Millisecond)
	if slices.ContainsFunc(h.rec.list(), func(st proto.ComputeContainerStatus) bool { return st.Removed }) {
		t.Fatal("removed with its disk attached")
	}
	h.disks.with(func() { delete(h.disks.fail, "detach") })
	h.rec.wait(t, "removed", func(st proto.ComputeContainerStatus) bool { return st.Removed })
	// The closed volume goes through the trash like any other.
	if !h.files(t, volID, proto.ComputeContainerVolumeInTrash) {
		t.Fatal("not in the trash")
	}
	h.run2(t, spec)
	eventually(t, "attached again", func() (on bool) {
		h.disks.with(func() { on = len(h.disks.attached) == 1 })
		return on
	})
}

func (h *harness) run2(t *testing.T, spec proto.ComputeContainer) {
	t.Helper()
	spec.ID, spec.Desired = "cc-0123456789ac", proto.ComputeContainerDesiredRunning
	h.apply(spec)
	h.rec.wait(t, "running", func(st proto.ComputeContainerStatus) bool {
		return st.ID == spec.ID && st.State == proto.ComputeContainerRunning
	})
}

func TestAnUnknownFormatIsRefused(t *testing.T) {
	h := newHarness(t)
	spec := h.diskSpec()
	spec.Mounts[0].Format = "tape"
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerMount)
}
