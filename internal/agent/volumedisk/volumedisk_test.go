package volumedisk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/storagemount"
)

// host is a node's mount table and commands: mount adds an entry with a loop
// device, umount refuses a busy one as umount(8) does.
type host struct {
	mounts []storagemount.MountEntry
	calls  []string
	fail   string // the command that fails
	busy   bool
}

func (h *host) tool() Tool {
	return Tool{Host: "one 1", Run: h.run, Mounts: func() ([]storagemount.MountEntry, error) { return h.mounts, nil }}
}

func (h *host) run(_ context.Context, name string, args ...string) (string, error) {
	h.calls = append(h.calls, name)
	if name == h.fail {
		return name + ": Operation not permitted\n", errors.New("exit status 1")
	}
	last := args[len(args)-1]
	switch name {
	case "mount":
		h.mounts = append(h.mounts, storagemount.MountEntry{MountPoint: last, FSType: "ext4", Source: "/dev/loop7"})
	case "umount":
		if h.busy {
			return "umount: " + last + ": target is busy.\n", errors.New("exit status 32")
		}
		h.mounts = slices.DeleteFunc(h.mounts, func(m storagemount.MountEntry) bool { return m.MountPoint == last })
	}
	return "", nil
}

func (h *host) took(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(h.calls, want) {
		t.Fatalf("commands %v, want %v", h.calls, want)
	}
	h.calls = nil
}

const size = 1 << 30

func TestADiskIsMadeOnceAndGrows(t *testing.T) {
	h, dir := &host{}, t.TempDir()
	image, mount := filepath.Join(dir, "disk.img"), filepath.Join(dir, "a/mnt")
	if err := h.tool().Attach(t.Context(), image, mount, size); err != nil {
		t.Fatal(err)
	}
	h.took(t, "mkfs.ext4", "mount", "losetup", "resize2fs")
	if err := h.tool().Attach(t.Context(), image, mount, 2*size); err != nil {
		t.Fatal(err)
	}
	h.took(t, "losetup", "resize2fs")
	if info, err := os.Stat(image); err != nil || info.Size() != 2*size {
		t.Fatalf("image = %v, %v", info, err)
	}
	if err := h.tool().Attach(t.Context(), image, mount, size); !errors.Is(err, ErrShrink) {
		t.Fatalf("a smaller size gave %v", err)
	}
	h.took(t)
	h.busy = true
	if err := h.tool().Detach(t.Context(), mount); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("a busy disk was detached: %v", err)
	}
	h.busy, h.calls = false, nil
	for range 2 { // the second finds nothing to do
		if err := h.tool().Detach(t.Context(), mount); err != nil {
			t.Fatal(err)
		}
	}
	h.took(t, "umount")
}

func TestAFailureLeavesNoHalfMadeImage(t *testing.T) {
	for _, command := range []string{"mkfs.ext4", "mount", "losetup", "resize2fs"} {
		h, dir := &host{fail: command}, t.TempDir()
		image, mount := filepath.Join(dir, "disk.img"), filepath.Join(dir, "mnt")
		err := h.tool().Attach(t.Context(), image, mount, size)
		if err == nil || !strings.Contains(err.Error(), command+": exit status 1: "+command+": Operation not permitted") {
			t.Errorf("%s: err = %v", command, err)
		}
		if _, err := os.Stat(image); (err == nil) != (command != "mkfs.ext4") {
			t.Errorf("%s: image %v", command, err)
		}
		if _, err := os.Stat(image + ".new"); err == nil {
			t.Errorf("%s left its temporary image", command)
		}
		h.fail = ""
		if err := h.tool().Attach(t.Context(), image, mount, size); err != nil {
			t.Errorf("%s: the next try: %v", command, err)
		}
	}
}

func TestRefusals(t *testing.T) {
	dir := t.TempDir()
	image, mount := filepath.Join(dir, "disk.img"), filepath.Join(dir, "mnt")
	h := &host{}
	if err := h.tool().Attach(t.Context(), image, mount, MinBytes-1); !errors.Is(err, ErrTooSmall) {
		t.Errorf("too small: %v", err)
	}
	if err := os.Symlink("/etc/passwd", image); err != nil {
		t.Fatal(err)
	}
	if err := h.tool().Attach(t.Context(), image, mount, size); err == nil {
		t.Error("a symbolic link was taken for an image")
	}
	h.mounts = []storagemount.MountEntry{{MountPoint: mount, FSType: "nfs4", Source: "nas:/x"}}
	if err := h.tool().Detach(t.Context(), mount); err == nil {
		t.Error("another mount was detached")
	}
	h.took(t)
	unreadable := Tool{Host: "one 1", Run: h.run, Mounts: func() ([]storagemount.MountEntry, error) { return nil, errors.New("no table") }}
	if err := unreadable.Detach(t.Context(), mount); err == nil {
		t.Error("an unreadable mount table passed for a detached disk")
	}
}

func TestAnotherHostIsRefusedUntilTheDiskIsReleased(t *testing.T) {
	dir := t.TempDir()
	image, mount := filepath.Join(dir, "disk.img"), filepath.Join(dir, "mnt")
	here, there := &host{}, &host{}
	other := there.tool()
	other.Host = "two 2"
	if err := here.tool().Attach(t.Context(), image, mount, size); err != nil {
		t.Fatal(err)
	}
	refused := func(when string) {
		t.Helper()
		var held *HeldError
		if err := other.Attach(t.Context(), image, mount, size); !errors.As(err, &held) || held.Host != "one" || !strings.Contains(err.Error(), held.File) {
			t.Fatalf("%s: %v", when, err)
		}
		there.took(t)
	}
	refused("attached")
	if err := other.Release(image); err != nil { // not its own
		t.Fatal(err)
	}
	if err := here.tool().Detach(t.Context(), mount); err != nil {
		t.Fatal(err)
	}
	refused("detached but not released")
	busy := here.tool()
	busy.Backing = func() ([]string, error) { return []string{image}, nil }
	if err := busy.Release(image); err == nil {
		t.Fatal("released while a loop device has it")
	}
	refused("in use")
	for range 2 {
		if err := here.tool().Release(image); err != nil {
			t.Fatal(err)
		}
	}
	if err := other.Attach(t.Context(), image, mount, size); err != nil {
		t.Fatal(err)
	}
	if on, err := other.Attached(mount); err != nil || !on {
		t.Fatalf("attached = %v, %v", on, err)
	}
}
