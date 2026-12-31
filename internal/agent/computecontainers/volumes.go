package computecontainers

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/agent/storagemount"
	"gpuworks.ai/gpuworks/internal/proto"
)

// A deleted data volume is first moved to the trash of its storage, a rename:
// nothing can mount it there and every file is kept. Erasing it is the only
// place where this package removes a user's files. It takes a volume's ID and
// never a path, works on nothing but that volume's two directories, and only
// ever erases inside the trash.

// volumeHolds are the volumes whose files are being erased or copied now, by
// one at a time.
type volumeHolds struct {
	mu   sync.Mutex
	busy map[string]bool
}

func (e *volumeHolds) begin(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.busy[id] {
		return false
	}
	if e.busy == nil {
		e.busy = map[string]bool{}
	}
	e.busy[id] = true
	return true
}

func (e *volumeHolds) held(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.busy[id]
}

func (e *volumeHolds) end(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.busy, id)
}

// VolumeFiles brings a data volume's files to where the server wants them.
func (m *Manager) VolumeFiles(p proto.ComputeContainerVolumeFilesParams) (proto.ComputeContainerVolumeFilesResult, error) {
	var out proto.ComputeContainerVolumeFilesResult
	if !proto.ValidComputeContainerVolumeID(p.VolumeID) {
		return out, fmt.Errorf("%q is not a data volume's id", p.VolumeID)
	}
	if user := m.volumeUser(p.VolumeID, false); user != "" {
		return out, fmt.Errorf("compute container %s has data volume %s", user, p.VolumeID)
	}
	if p.Want == proto.ComputeContainerVolumeErased {
		m.copies.cancelInto(p.VolumeID) // the erasing waits for its end
		if err := (diskVolumes{m}).abandon(p.StorageID, p.VolumeID); err != nil {
			return out, err
		}
	} else {
		if !m.volumes.begin(p.VolumeID) {
			return out, fmt.Errorf("data volume %s is being copied or erased", p.VolumeID)
		}
		defer m.volumes.end(p.VolumeID)
	}
	root, err := m.storageRoot(p.StorageID, true)
	if err != nil {
		return out, err
	}
	place, trash := proto.ComputeContainerVolumeRel(p.VolumeID), proto.ComputeContainerVolumeTrashRel(p.VolumeID)
	var act func() error
	switch p.Want {
	case proto.ComputeContainerVolumeInPlace:
		act = func() error { out.Done = true; return moveDir(root, trash, place) }
	case proto.ComputeContainerVolumeInTrash:
		act = func() error { out.Done = true; return moveDir(root, place, trash) }
	case proto.ComputeContainerVolumeErased:
		act = func() (err error) { out.Done, err = m.erase(root, p.VolumeID); return err }
	default:
		return out, fmt.Errorf("a data volume's files cannot be %q", p.Want)
	}
	if err := m.storageDo(p.StorageID, "compute_containers.volume", mountTimeout, act); err != nil {
		return proto.ComputeContainerVolumeFilesResult{}, fmt.Errorf("data volume %s on storage %d: %w", p.VolumeID, p.StorageID, err)
	}
	return out, nil
}

// volumeUser is a compute container of this node that has volume id, "" for
// none. runs narrows it to those that run or are to.
func (m *Manager) volumeUser(id string, runs bool) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.workers {
		if runs && w.spec.Desired != proto.ComputeContainerDesiredRunning {
			continue
		}
		for _, mount := range w.spec.Mounts {
			if mount.Volume && path.Base(mount.Rel) == id {
				return w.id
			}
		}
	}
	return ""
}

// untrash puts the files of a mounted volume back in place, should they still
// be in the trash.
func (m *Manager) untrash(mount proto.ComputeContainerMount) error {
	id := path.Base(mount.Rel)
	if !proto.ValidComputeContainerVolumeID(id) || mount.Rel != proto.ComputeContainerVolumeRel(id) {
		return nil
	}
	root, err := m.storageRoot(mount.StorageID, true)
	if err != nil {
		return err
	}
	return m.storageDo(mount.StorageID, "compute_containers.volume", mountTimeout, func() error {
		return moveDir(root, proto.ComputeContainerVolumeTrashRel(id), mount.Rel)
	})
}

// erase removes volume id for good and reports whether nothing is left of it.
// The removal itself runs in the background: a volume can hold millions of
// files.
func (m *Manager) erase(root storagefiles.Root, id string) (bool, error) {
	if !m.volumes.begin(id) {
		return false, nil // still at it
	}
	dir, err := toErase(root, id)
	if err != nil || dir == "" {
		m.volumes.end(id)
		return err == nil, err
	}
	go func() {
		defer m.volumes.end(id)
		// RemoveAll follows no symbolic link.
		if err := os.RemoveAll(dir); err != nil {
			m.log.Warn("data volume not erased yet", "volume", id, "err", err)
		}
	}()
	return false, nil
}

// toErase is volume id's directory in the trash, moved there first when it is
// still in place, "" when neither exists.
func toErase(root storagefiles.Root, id string) (string, error) {
	place, trash := proto.ComputeContainerVolumeRel(id), proto.ComputeContainerVolumeTrashRel(id)
	dir, err := noLinkDir(root, trash, false, unknownUser)
	if errors.Is(err, fs.ErrNotExist) {
		if err := moveDir(root, place, trash); err != nil {
			return "", err
		}
		dir, err = noLinkDir(root, trash, false, unknownUser)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return dir, refuseMountsIn(dir)
}

// moveDir renames the directory from to to, both below root. One that is not
// at from is taken to be moved already, or never to have been made; one that
// is at both ends is refused, never merged.
func moveDir(root storagefiles.Root, from, to string) error {
	source, err := noLinkDir(root, from, false, unknownUser)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	parent, err := noLinkDir(root, path.Dir(to), true, unknownUser)
	if err != nil {
		return err
	}
	target := filepath.Join(parent, path.Base(to))
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("both %q and %q exist", from, to)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(source, target)
}

// refuseMountsIn refuses a directory that something is mounted on or in: the
// files there are not the volume's.
func refuseMountsIn(dir string) error {
	f, err := os.Open("/proc/self/mountinfo")
	if errors.Is(err, fs.ErrNotExist) {
		return nil // not Linux: no node that runs compute containers
	}
	if err != nil {
		return err
	}
	defer f.Close()
	mounts, err := storagemount.ParseMountinfo(f)
	if err != nil {
		return err
	}
	return mountIn(dir, mounts)
}

func mountIn(dir string, mounts []storagemount.MountEntry) error {
	for _, entry := range mounts {
		if entry.MountPoint == dir || strings.HasPrefix(entry.MountPoint, dir+string(filepath.Separator)) {
			return fmt.Errorf("%s is mounted inside it", entry.MountPoint)
		}
	}
	return nil
}
