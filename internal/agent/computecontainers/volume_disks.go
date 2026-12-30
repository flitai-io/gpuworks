package computecontainers

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// diskVolumes keep their files in a disk image in the volume's directory. It is
// attached below the agent's state directory from the start of the container
// until its stop, so the trash moves and erases a closed volume like any other.
type diskVolumes struct{ m *Manager }

const (
	diskImage = "disk.img"
	// diskTimeout bounds making, attaching or growing one disk.
	diskTimeout = 2 * time.Minute
)

// at is where the disk of a volume is attached on this node.
func (f diskVolumes) at(mount proto.ComputeContainerMount) (string, error) {
	id, err := volumeID(mount)
	if err != nil {
		return "", err
	}
	state, err := f.m.stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "volumes", id), nil
}

func rootUser() int { return 0 }

func (f diskVolumes) open(ctx context.Context, mount proto.ComputeContainerMount, owner func() int) (string, error) {
	at, err := f.at(mount)
	if err != nil {
		return "", err
	}
	dir, err := f.m.volumeDir(mount, rootUser) // the user sees the disk, not its image
	if err != nil {
		return "", err
	}
	return at, f.m.storageDo(mount.StorageID, "compute_containers.disk", diskTimeout, func() error {
		if err := f.m.cfg.Disks.Attach(ctx, filepath.Join(dir, diskImage), at, mount.LimitBytes); err != nil {
			return err
		}
		return handOver(at, owner)
	})
}

// handOver gives a new disk to the image's user, as makeDir does a new
// directory. A new ext4 has a lost+found, which goes last: a disk without one
// is the user's and stays as it is.
func handOver(at string, owner func() int) error {
	fresh := filepath.Join(at, "lost+found")
	if _, err := os.Lstat(fresh); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := giveTo(at, owner()); err != nil {
		return err
	}
	// The user may have made one that holds files.
	if err := os.Remove(fresh); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// limit grows an open disk. A closed one is grown when it is opened.
func (f diskVolumes) limit(ctx context.Context, mount proto.ComputeContainerMount, _ string) (bool, error) {
	at, err := f.at(mount)
	if err != nil {
		return false, err
	}
	if on, err := f.m.cfg.Disks.Attached(at); err != nil || !on {
		return err == nil, err
	}
	dir, err := f.m.storageDir(mount, false, unknownUser)
	if err != nil {
		return false, err
	}
	err = f.m.storageDo(mount.StorageID, "compute_containers.disk", diskTimeout, func() error {
		return f.m.cfg.Disks.Attach(ctx, filepath.Join(dir, diskImage), at, mount.LimitBytes)
	})
	return err == nil, err
}

func (f diskVolumes) used(_ context.Context, mount proto.ComputeContainerMount) (*int64, error) {
	at, err := f.at(mount)
	if err != nil {
		return nil, err
	}
	if on, err := f.m.cfg.Disks.Attached(at); err != nil || !on {
		return nil, err
	}
	used, err := f.m.cfg.Disks.Used(at)
	return &used, err
}

// abandon detaches the disk of a volume to be erased, should one be left
// attached: by a copy that ended with its agent.
func (f diskVolumes) abandon(storageID uint, id string) error {
	mount := proto.ComputeContainerMount{StorageID: storageID, Rel: proto.ComputeContainerVolumeRel(id)}
	at, err := f.at(mount)
	if err != nil || f.m.volumes.held(id) {
		return nil //nolint:nilerr // No disk was ever attached, or its holder detaches it.
	}
	if on, err := f.m.cfg.Disks.Attached(at); err != nil || !on {
		return err
	}
	return f.close(f.m.ctx, mount)
}

// close detaches the disk. A storage that is away then only keeps the disk held
// by this node, which can attach it again.
func (f diskVolumes) close(ctx context.Context, mount proto.ComputeContainerMount) error {
	at, err := f.at(mount)
	if err != nil {
		return nil //nolint:nilerr // It was never opened.
	}
	if err := f.m.cfg.Disks.Detach(ctx, at); err != nil {
		return err
	}
	// Remove takes an empty directory only, never a disk still attached.
	if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	dir, err := f.m.storageDir(mount, false, unknownUser)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = f.m.storageDo(mount.StorageID, "compute_containers.disk", mountTimeout, func() error {
			return f.m.cfg.Disks.Release(filepath.Join(dir, diskImage))
		})
	}
	if err != nil {
		f.m.log.Warn("data volume still held by this node", "dir", at, "err", err)
	}
	return nil
}
