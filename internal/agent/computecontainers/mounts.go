package computecontainers

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

// mountTimeout bounds the filesystem work of one mount, so a hung NFS mount
// fails the start instead of holding the worker.
const mountTimeout = 30 * time.Second

// mounts turns the body's storage directories and models into bind mounts for
// a container of image. The data volume is made when missing and opened; a
// shared directory must exist.
// Neither may be the storage root or be reached through a symbolic link, so
// the directory bound is the one named. Models are bound read-only.
func (m *Manager) mounts(ctx context.Context, spec proto.ComputeContainer, image string) ([]runtime.Mount, error) {
	out := make([]runtime.Mount, 0, len(spec.Mounts)+len(spec.Models)+1)
	for _, mount := range spec.Mounts {
		var source string
		var err error
		if mount.Volume {
			source, err = m.openVolume(ctx, mount, func() int { return m.imageUser(ctx, image) })
		} else {
			source, err = m.storageDir(mount, false, unknownUser)
		}
		if err != nil {
			return nil, mountFailure(err)
		}
		out = append(out, runtime.Mount{Source: source, Target: mount.Target, ReadOnly: mount.ReadOnly})
	}
	for _, model := range spec.Models {
		info, err := os.Stat(model.HostPath)
		if !filepath.IsAbs(model.HostPath) || !path.IsAbs(model.Target) || err != nil || !info.IsDir() {
			return nil, &notReady{failure{proto.ErrorComputeContainerModelUnavailable,
				fmt.Sprintf("model %s: %q is not a directory on this node", model.Name, model.HostPath)}, m.cfg.ModelWait}
		}
		out = append(out, runtime.Mount{Source: model.HostPath, Target: model.Target, ReadOnly: true})
	}
	return out, nil
}

// mountFailure is a start that ended at one of its directories.
func mountFailure(err error) error {
	var lacking *notReady
	if errors.As(err, &lacking) {
		return lacking
	}
	return &failure{proto.ErrorComputeContainerMount, err.Error()}
}

// reserved reports whether a shared directory is or holds what the platform
// keeps for itself on a storage: the root, or any path with a hidden name of
// the platform's (proto.StorageMetaDir and what its agents work in).
func reserved(clean string) bool {
	for _, part := range strings.Split(clean, "/") {
		if strings.HasPrefix(part, ".") && strings.Contains(part, proto.StorageMetaDir) {
			return true
		}
	}
	return clean == ""
}

// unknownUser is an image user that could not be resolved.
const unknownUser = -1

// imageUser is the numeric user the image's containers run as, unknownUser
// when the runtime cannot tell.
func (m *Manager) imageUser(ctx context.Context, image string) int {
	resolver, ok := m.cfg.Driver().(runtime.ImageUserResolver)
	if !ok || image == "" {
		return unknownUser
	}
	uid, err := resolver.ImageUserID(ctx, image)
	if err != nil {
		m.log.Warn("user of the compute container's image unknown", "image", image, "err", err)
		return unknownUser
	}
	return uid
}

// storageDir resolves one mount's directory on this node; with create a
// missing one is made for the user uid.
func (m *Manager) storageDir(mount proto.ComputeContainerMount, create bool, uid int) (string, error) {
	if !path.IsAbs(mount.Target) || path.Clean(mount.Target) != mount.Target || mount.Target == "/" ||
		mount.Target == proto.ComputeContainerAccessDir {
		return "", fmt.Errorf("mount target %q is not allowed", mount.Target)
	}
	clean, err := proto.CleanStorageRel(mount.Rel)
	if err != nil {
		return "", err
	}
	if clean == "" || (!mount.Volume && reserved(clean)) {
		return "", fmt.Errorf("storage %d path %q is kept by the platform and is not mounted", mount.StorageID, mount.Rel)
	}
	root, err := m.storageRoot(mount.StorageID, !mount.ReadOnly)
	if err != nil {
		return "", err
	}
	var source string
	resolve := func() error {
		var err error
		source, err = noLinkDir(root, clean, create && root.Writable, uid)
		return err
	}
	if err := m.storageDo(mount.StorageID, "compute_containers.mount", mountTimeout, resolve); err != nil {
		return "", fmt.Errorf("storage %d directory %q: %w", mount.StorageID, mount.Rel, err)
	}
	return source, nil
}

// storageRoot is storage id as this node can use it now.
func (m *Manager) storageRoot(id uint, write bool) (storagefiles.Root, error) {
	if m.cfg.StorageRoot == nil {
		return storagefiles.Root{}, errors.New("storages are not available on this agent")
	}
	root, err := m.cfg.StorageRoot(id)
	switch {
	case err != nil:
		return root, err
	case !root.Ready || strings.TrimSpace(root.Dir) == "":
		return root, &notReady{failure: failure{proto.ErrorComputeContainerStorageNotReady, fmt.Sprintf("storage %d is not ready on this node", id)}}
	case write && !root.Writable:
		return root, fmt.Errorf("storage %d is read-only on this node", id)
	}
	return root, nil
}

// storageDo runs fn, filesystem work below storage id, for at most limit. While one that took longer still runs, another of the same op
// on that storage is refused.
func (m *Manager) storageDo(id uint, op string, limit time.Duration, fn func() error) error {
	if m.cfg.StorageDo == nil {
		return fn()
	}
	return m.cfg.StorageDo(id, op, limit, fn)
}

// noLinkDir is rel below root, a directory reached without passing through a
// symbolic link (the root itself may be one). With create, what is missing is
// made 0775, and a missing last directory is set up for uid.
func noLinkDir(root storagefiles.Root, rel string, create bool, uid int) (string, error) {
	cur, err := filepath.EvalSymlinks(root.Dir)
	if err != nil {
		return "", err
	}
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) && create {
			owner := unknownUser
			if i == len(parts)-1 {
				owner = uid
			}
			if err := makeDir(cur, owner, i == len(parts)-1); err != nil {
				return "", err
			}
			info, err = os.Lstat(cur)
			if err != nil {
				return "", err
			}
		} else if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%q passes through a symbolic link", rel)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%q is not a directory", rel)
		}
	}
	return cur, nil
}

// makeDir makes one directory. A data volume (leaf) must be writable by the
// image's user: it is given to that user. An existing directory is never
// changed, its owner is the user's business.
func makeDir(dir string, uid int, leaf bool) error {
	if err := os.Mkdir(dir, 0o775); err != nil {
		return err
	}
	if !leaf {
		uid = 0
	}
	return giveTo(dir, uid)
}

// giveTo makes a new directory writable by the user uid. Where the user is
// unknown, or the share refuses the change of owner (root squashing), it is
// made writable by everyone with the sticky bit, as /tmp is: any user of the
// image can then use it and none can remove another's files.
func giveTo(dir string, uid int) error {
	mode := os.FileMode(0o775)
	if uid != 0 && (uid == unknownUser || os.Lchown(dir, uid, -1) != nil) {
		mode = 0o777 | os.ModeSticky
	}
	return os.Chmod(dir, mode) // Mkdir is subject to the umask
}
