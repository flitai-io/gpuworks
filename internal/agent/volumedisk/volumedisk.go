// Package volumedisk holds a directory of files to a size on any file system:
// the files live in an ext4 image, a sparse file of that size, which is mounted
// through a loop device. The image takes only what is written to it, gives back
// what is deleted, and grows while it is mounted. It never shrinks.
//
// One image is attached by one host at a time: two would destroy it. The host
// that has it says so in a file beside the image, and any other is refused
// until that host detached and released it.
package volumedisk

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/storagemount"
)

// MinBytes is the smallest disk: below it ext4 keeps too little for files.
const MinBytes = 64 << 20

// ErrTooSmall refuses a size below MinBytes, ErrShrink one below the disk's.
var (
	ErrTooSmall = fmt.Errorf("a volume's disk has at least %d bytes", MinBytes)
	ErrShrink   = errors.New("a volume's disk does not shrink")
)

// Tool runs the host's commands. The zero value is the host's own.
type Tool struct {
	// Run returns a command's combined output; nil runs it on the host.
	Run func(ctx context.Context, name string, args ...string) (string, error)
	// Mounts is the host's mount table; nil reads /proc/self/mountinfo.
	Mounts func() ([]storagemount.MountEntry, error)
	// Backing are the files behind the host's loop devices; nil reads /sys.
	Backing func() ([]string, error)
	// Host names this host among those that reach the images; "" reads it.
	Host string
}

// Attach makes the disk in the file image available at the directory mount,
// with room for size bytes. It makes the image when there is none, and grows a
// smaller one; one attached already is only grown.
func (t Tool) Attach(ctx context.Context, image, mount string, size int64) error {
	if size < MinBytes {
		return ErrTooSmall
	}
	if err := t.claim(image); err != nil {
		return err
	}
	info, err := os.Lstat(image)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := t.create(ctx, image, size); err != nil {
			return err
		}
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return fmt.Errorf("%s is not a disk image", image)
	case info.Size() > size:
		return fmt.Errorf("%w: it has %d bytes", ErrShrink, info.Size())
	}
	device, err := t.device(mount)
	if err != nil {
		return err
	}
	if device == "" {
		if err := os.MkdirAll(mount, 0o711); err != nil {
			return err
		}
		if err := t.run(ctx, "mount", "-t", "ext4", "-o", mountOptions, image, mount); err != nil {
			return err
		}
		if device, err = t.device(mount); err != nil {
			return err
		}
		if device == "" {
			return fmt.Errorf("%s is not mounted on %s after mount succeeded", image, mount)
		}
	}
	return t.grow(ctx, image, device, size)
}

// mountOptions: discard returns the space of deleted files to the storage; a
// damaged file system is not written to any further.
const mountOptions = "loop,discard,nodev,nosuid,errors=remount-ro"

// Attached reports whether a disk is attached at the directory mount.
func (t Tool) Attached(mount string) (bool, error) {
	device, err := t.device(mount)
	return device != "", err
}

// Used is how many bytes of the disk attached at the directory mount are taken.
func (t Tool) Used(mount string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(mount, &st); err != nil {
		return 0, err
	}
	return int64(st.Blocks-st.Bfree) * int64(st.Bsize), nil
}

// Detach takes the disk from the directory mount, writing what is pending. It
// fails while something uses the disk. A disk that is not attached is no error.
func (t Tool) Detach(ctx context.Context, mount string) error {
	device, err := t.device(mount)
	if err != nil || device == "" {
		return err
	}
	// The loop device goes with its last mount.
	return t.run(ctx, "umount", mount)
}

// create makes the image under another name first: one that exists is whole.
func (t Tool) create(ctx context.Context, image string, size int64) (err error) {
	tmp := image + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if err := errors.Join(f.Truncate(size), f.Close()); err != nil {
		return err
	}
	// -m 0: nothing is set aside for the host's root, the disk is the user's.
	if err := t.run(ctx, "mkfs.ext4", "-q", "-F", "-m", "0", tmp); err != nil {
		return err
	}
	return os.Rename(tmp, image)
}

// grow brings image, its loop device and its file system to size. Each step is
// repeated by the next Attach when an earlier one was cut short.
func (t Tool) grow(ctx context.Context, image, device string, size int64) error {
	info, err := os.Stat(image)
	if err != nil {
		return err
	}
	if info.Size() < size {
		if err := os.Truncate(image, size); err != nil {
			return err
		}
	}
	if err := t.run(ctx, "losetup", "--set-capacity", device); err != nil {
		return err
	}
	return t.run(ctx, "resize2fs", device)
}

// device is what is mounted on the directory mount, "" for nothing.
func (t Tool) device(mount string) (string, error) {
	mounts, err := t.mounts()
	if err != nil {
		return "", err
	}
	for i := len(mounts) - 1; i >= 0; i-- { // the last one is on top
		if mounts[i].MountPoint != mount {
			continue
		}
		if source := mounts[i].Source; strings.HasPrefix(source, "/dev/loop") {
			if _, err := strconv.Atoi(strings.TrimPrefix(source, "/dev/loop")); err == nil {
				return source, nil
			}
		}
		return "", fmt.Errorf("%s has something else mounted on it: %s", mount, mounts[i].Source)
	}
	return "", nil
}

func (t Tool) mounts() ([]storagemount.MountEntry, error) {
	if t.Mounts != nil {
		return t.Mounts()
	}
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return storagemount.ParseMountinfo(f)
}

// commandTimeout bounds one command: a disk of a few TiB is made in seconds.
const commandTimeout = 2 * time.Minute

func (t Tool) run(ctx context.Context, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	run := t.Run
	if run == nil {
		run = hostRun
	}
	out, err := run(ctx, name, args...)
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(out))
	}
	return nil
}
