package computecontainers

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"

	"gpuworks.ai/gpuworks/internal/agent/dirsize"
	"gpuworks.ai/gpuworks/internal/proto"
)

// volumeFormat is one way to keep a data volume's files and to hold them to
// the volume's limit (proto.ComputeContainerVolume*). Everything the formats
// differ in is here; the rest of the package knows a volume by its mount.
type volumeFormat interface {
	// open makes the volume available, making it for the user owner says when
	// it is missing, and returns the directory a container binds. One that is open
	// stays as it is.
	open(ctx context.Context, mount proto.ComputeContainerMount, owner func() int) (string, error)
	// limit holds the volume to a changed limit and reports whether it cannot
	// grow over it. An error is worth another try. id is the compute container's.
	limit(ctx context.Context, mount proto.ComputeContainerMount, id string) (holds bool, err error)
	// used is how many bytes the volume takes, nil when that cannot be told now.
	used(ctx context.Context, mount proto.ComputeContainerMount) (*int64, error)
	// close ends what open began, once no container uses the volume.
	close(ctx context.Context, mount proto.ComputeContainerMount) error
}

func (m *Manager) volumeFormat(mount proto.ComputeContainerMount) (volumeFormat, error) {
	switch mount.Format {
	case proto.ComputeContainerVolumeDirectory:
		return directoryVolumes{m}, nil
	case proto.ComputeContainerVolumeDisk:
		return diskVolumes{m}, nil
	}
	return nil, fmt.Errorf("this agent does not know data volumes of the format %q", mount.Format)
}

// volumeMount is the data volume of a body, nil for none.
func volumeMount(spec proto.ComputeContainer) *proto.ComputeContainerMount {
	for i := range spec.Mounts {
		if spec.Mounts[i].Volume {
			return &spec.Mounts[i]
		}
	}
	return nil
}

func (m *Manager) openVolume(ctx context.Context, mount proto.ComputeContainerMount, owner func() int) (string, error) {
	format, err := m.volumeFormat(mount)
	if err != nil {
		return "", err
	}
	if id, err := volumeID(mount); err == nil && m.volumes.held(id) {
		return "", fmt.Errorf("data volume %s is being copied or erased", id)
	}
	return format.open(ctx, mount, owner)
}

// closeVolume closes the data volume of spec, if it has one.
func (m *Manager) closeVolume(ctx context.Context, spec proto.ComputeContainer) error {
	mount := volumeMount(spec)
	if mount == nil {
		return nil
	}
	format, err := m.volumeFormat(*mount)
	if err != nil {
		return nil //nolint:nilerr // It was never opened.
	}
	if id, err := volumeID(*mount); err == nil && m.volumes.held(id) {
		return nil // by a copy, which closes it when it ends
	}
	return format.close(ctx, *mount)
}

// limitVolume holds the data volume to its limit, once per change of it.
func (w *worker) limitVolume(ctx context.Context, spec proto.ComputeContainer) {
	mount := volumeMount(spec)
	if mount == nil || (w.limitApplied != nil && *w.limitApplied == mount.LimitBytes) {
		return
	}
	if w.limitApplied == nil && mount.LimitBytes <= 0 {
		return // nothing to put into force, nothing to take back
	}
	format, err := w.m.volumeFormat(*mount)
	if err != nil {
		return // refused when it was opened
	}
	holds, err := format.limit(ctx, *mount, w.id)
	if err != nil {
		if ctx.Err() == nil && !w.limitWarned {
			w.limitWarned = true
			w.m.log.Warn("data volume not held to its new limit yet", "compute_container", w.id, "limit_bytes", mount.LimitBytes, "err", err)
		}
		return
	}
	applied := mount.LimitBytes
	w.limitApplied, w.limited, w.limitWarned = &applied, holds, false
}

// volumeDir is a volume's directory on its storage, made for the user owner
// says when it is missing.
func (m *Manager) volumeDir(mount proto.ComputeContainerMount, owner func() int) (string, error) {
	dir, err := m.storageDir(mount, false, unknownUser)
	if !errors.Is(err, fs.ErrNotExist) {
		return dir, err
	}
	// A mounted volume is not a deleted one: files still in the trash come
	// back before an empty directory hides them.
	if err := m.untrash(mount); err != nil {
		return "", err
	}
	return m.storageDir(mount, true, owner())
}

// directoryVolumes keep their files in a directory of the storage, limited
// where the file system has project quotas.
type directoryVolumes struct{ m *Manager }

func (f directoryVolumes) open(_ context.Context, mount proto.ComputeContainerMount, owner func() int) (string, error) {
	return f.m.volumeDir(mount, owner)
}

func (f directoryVolumes) limit(_ context.Context, mount proto.ComputeContainerMount, id string) (bool, error) {
	dir, err := f.m.storageDir(mount, false, unknownUser)
	if err != nil {
		return false, err
	}
	limit := max(mount.LimitBytes, 0)
	if err := f.m.cfg.Quota.Apply(dir, projectID(id), limit); err != nil {
		if limit > 0 {
			f.m.log.Info("data volume has no project quota", "compute_container", id, "dir", dir, "reason", err)
		}
		return false, nil // the file system's way, not a fault
	}
	return limit > 0, nil
}

func (f directoryVolumes) used(ctx context.Context, mount proto.ComputeContainerMount) (*int64, error) {
	dir, err := f.m.storageDir(mount, false, unknownUser)
	if err != nil {
		return nil, err
	}
	size, err := dirsize.Bytes(ctx, dir)
	return &size, err
}

func (directoryVolumes) close(context.Context, proto.ComputeContainerMount) error { return nil }

// volumeID is the id in a volume's place on its storage.
func volumeID(mount proto.ComputeContainerMount) (string, error) {
	id := path.Base(mount.Rel)
	if !proto.ValidComputeContainerVolumeID(id) || mount.Rel != proto.ComputeContainerVolumeRel(id) {
		return "", fmt.Errorf("%q is not a data volume's place", mount.Rel)
	}
	return id, nil
}
