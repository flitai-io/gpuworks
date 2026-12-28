package computecontainers

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/agent/storagemount"
	"gpuworks.ai/gpuworks/internal/proto"
)

const volID = "vol-0123456789ab"

func (h *harness) volumePath(rel string) string { return filepath.Join(h.storage, rel) }

// seedVolume writes a volume with a file, and a link out of it.
func (h *harness) seedVolume(t *testing.T, id, outside string) {
	t.Helper()
	dir := h.volumePath(proto.ComputeContainerVolumeRel(id))
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "model.bin"), []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) files(t *testing.T, id, want string) bool {
	t.Helper()
	out, err := h.m.VolumeFiles(proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: id, Want: want})
	if err != nil {
		t.Fatalf("%s: %v", want, err)
	}
	return out.Done
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func readFile(path string) string { b, _ := os.ReadFile(path); return string(b) }

func TestAVolumeMovesToTheTrashAndBackWithItsFiles(t *testing.T) {
	h := newHarness(t)
	h.seedVolume(t, volID, t.TempDir())
	place, trash := h.volumePath(proto.ComputeContainerVolumeRel(volID)), h.volumePath(proto.ComputeContainerVolumeTrashRel(volID))
	for range 2 { // asked twice
		if !h.files(t, volID, proto.ComputeContainerVolumeInTrash) || exists(place) || readFile(filepath.Join(trash, "sub", "model.bin")) != "weights" {
			t.Fatal("the volume is not in the trash as it was")
		}
	}
	for range 2 {
		if !h.files(t, volID, proto.ComputeContainerVolumeInPlace) || exists(trash) || readFile(filepath.Join(place, "sub", "model.bin")) != "weights" {
			t.Fatal("the volume is not back as it was")
		}
	}
	// One that was never mounted has no directory.
	if !h.files(t, "vol-ffffffffffff", proto.ComputeContainerVolumeInTrash) {
		t.Fatal("a volume without files is not done")
	}
}

// Erasing takes the volume from either place and nothing else: not its
// neighbours, and not what a link inside it points to.
func TestErasingAVolumeRemovesThatVolumeOnly(t *testing.T) {
	const other = "vol-0123456789ac"
	for _, trashed := range []bool{false, true} {
		h := newHarness(t)
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "keep"), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.seedVolume(t, volID, outside)
		h.seedVolume(t, other, outside)
		if trashed {
			h.files(t, volID, proto.ComputeContainerVolumeInTrash)
		}
		eventually(t, "the volume to be erased", func() bool { return h.files(t, volID, proto.ComputeContainerVolumeErased) })
		if exists(h.volumePath(proto.ComputeContainerVolumeRel(volID))) || exists(h.volumePath(proto.ComputeContainerVolumeTrashRel(volID))) {
			t.Fatal("files are left")
		}
		if readFile(filepath.Join(outside, "keep")) != "mine" ||
			readFile(filepath.Join(h.volumePath(proto.ComputeContainerVolumeRel(other)), "sub", "model.bin")) != "weights" {
			t.Fatal("something else was removed")
		}
	}
}

func TestVolumeFilesRefusals(t *testing.T) {
	refused := func(t *testing.T, h *harness, p proto.ComputeContainerVolumeFilesParams) {
		t.Helper()
		if out, err := h.m.VolumeFiles(p); err == nil || out.Done {
			t.Errorf("%+v = %+v, want a refusal", p, out)
		}
	}
	t.Run("not a volume", func(t *testing.T) {
		h := newHarness(t)
		h.seedVolume(t, volID, t.TempDir())
		for _, id := range []string{"", ".", "..", "../volumes", volID + "/sub", "vol-0123456789AB", "cc-0123456789ab", "/etc"} {
			for _, want := range []string{proto.ComputeContainerVolumeInTrash, proto.ComputeContainerVolumeInPlace, proto.ComputeContainerVolumeErased} {
				refused(t, h, proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: id, Want: want})
			}
		}
		refused(t, h, proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: volID, Want: ""})
		refused(t, h, proto.ComputeContainerVolumeFilesParams{StorageID: 3, VolumeID: volID, Want: proto.ComputeContainerVolumeErased})
		if !exists(h.volumePath(proto.ComputeContainerVolumeRel(volID))) {
			t.Fatal("the volume is gone")
		}
	})
	t.Run("a container has it", func(t *testing.T) {
		h := newHarness(t)
		spec := h.spec()
		spec.Mounts[0].Rel = proto.ComputeContainerVolumeRel(volID)
		h.apply(spec)
		h.rec.state(t, proto.ComputeContainerRunning, "")
		for _, want := range []string{proto.ComputeContainerVolumeInTrash, proto.ComputeContainerVolumeErased} {
			refused(t, h, proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: volID, Want: want})
		}
	})
	t.Run("a link", func(t *testing.T) {
		for _, link := range []string{proto.ComputeContainerVolumeRel(volID), filepath.Dir(proto.ComputeContainerVolumeRel(volID)), filepath.Dir(proto.ComputeContainerVolumeTrashRel(volID))} {
			h := newHarness(t)
			outside := t.TempDir()
			if err := os.MkdirAll(filepath.Join(outside, volID), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(h.volumePath(link)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, h.volumePath(link)); err != nil {
				t.Fatal(err)
			}
			refused(t, h, proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: volID, Want: proto.ComputeContainerVolumeErased})
			if !exists(filepath.Join(outside, volID)) {
				t.Fatalf("%s: erased through a link", link)
			}
		}
	})
	t.Run("in both places", func(t *testing.T) {
		h := newHarness(t)
		h.seedVolume(t, volID, t.TempDir())
		if err := os.MkdirAll(h.volumePath(proto.ComputeContainerVolumeTrashRel(volID)), 0o755); err != nil {
			t.Fatal(err)
		}
		refused(t, h, proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: volID, Want: proto.ComputeContainerVolumeInTrash})
		refused(t, h, proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: volID, Want: proto.ComputeContainerVolumeInPlace})
	})
	t.Run("a read-only storage", func(t *testing.T) {
		h := newHarness(t, func(c *Config) {
			root := c.StorageRoot
			c.StorageRoot = func(id uint) (storagefiles.Root, error) { r, err := root(id); r.Writable = false; return r, err }
		})
		h.seedVolume(t, volID, t.TempDir())
		refused(t, h, proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: volID, Want: proto.ComputeContainerVolumeErased})
	})
	t.Run("a mount inside", func(t *testing.T) {
		mounts := []storagemount.MountEntry{{MountPoint: "/"}, {MountPoint: "/data"}, {MountPoint: "/data/vol-10"}}
		if err := mountIn("/data/vol-1", mounts); err != nil {
			t.Error(err)
		}
		for _, at := range []string{"/data/vol-1", "/data/vol-1/deep/nfs"} {
			if mountIn("/data/vol-1", append(mounts, storagemount.MountEntry{MountPoint: at})) == nil {
				t.Errorf("a mount at %s is not refused", at)
			}
		}
	})
}

// While one removal runs, asking again starts no second and says not done.
func TestADeletedComputeContainerLetsGoOfItsVolumeBeforeItSaysSo(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	spec.Mounts[0].Rel = proto.ComputeContainerVolumeRel(volID)
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	spec.Desired = proto.ComputeContainerDesiredDeleted
	h.apply(spec)
	removed := func(st proto.ComputeContainerStatus) bool { return st.Removed }
	h.rec.wait(t, "removed", removed)
	if out, err := h.m.VolumeFiles(proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: volID, Want: proto.ComputeContainerVolumeInTrash}); err != nil || !out.Done {
		t.Fatalf("to the trash = %+v, %v", out, err)
	}
	eventually(t, "the worker to end", func() bool {
		h.m.mu.Lock()
		defer h.m.mu.Unlock()
		return len(h.m.workers)+len(h.m.leaving) == 0
	})
	// A server that missed the report lists it again and is told again.
	h.rec.reset()
	h.sync(spec)
	h.rec.wait(t, "removed, told again", removed)
}

func TestErasingIsAskedAgainWhileItRuns(t *testing.T) {
	h := newHarness(t)
	h.seedVolume(t, volID, t.TempDir())
	if !h.m.volumes.begin(volID) {
		t.Fatal("busy already")
	}
	if h.files(t, volID, proto.ComputeContainerVolumeErased) || !exists(h.volumePath(proto.ComputeContainerVolumeRel(volID))) {
		t.Fatal("a second removal ran beside the first")
	}
	h.m.volumes.end(volID)
	eventually(t, "the volume to be erased", func() bool { return h.files(t, volID, proto.ComputeContainerVolumeErased) })
}

// A container that mounts a volume whose files are still in the trash gets
// those files, never an empty directory in their place.
func TestMountingBringsAVolumeBackFromTheTrash(t *testing.T) {
	h := newHarness(t)
	h.seedVolume(t, volID, t.TempDir())
	h.files(t, volID, proto.ComputeContainerVolumeInTrash)
	spec := h.spec()
	spec.Mounts[0].Rel = proto.ComputeContainerVolumeRel(volID)
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	if readFile(filepath.Join(h.volumePath(proto.ComputeContainerVolumeRel(volID)), "sub", "model.bin")) != "weights" {
		t.Fatal("the container has an empty volume")
	}
}

func TestAStorageThatDoesNotAnswerIsAnError(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.StorageDo = func(uint, string, time.Duration, func() error) error { return errors.New("storage does not answer") }
	})
	if out, err := h.m.VolumeFiles(proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: volID, Want: proto.ComputeContainerVolumeInTrash}); err == nil || out.Done {
		t.Fatalf("= %+v, %v", out, err)
	}
}
