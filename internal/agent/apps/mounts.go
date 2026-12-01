package apps

import (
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

// resolveMounts turns the storage directories of app's instance or job run
// into bind mounts. Each must lie inside the app's data directory
// (proto.AppDataRel), which the platform owns: it is resolved below its
// storage root on this node, created (0775) when missing — also when the
// container binds it read-only, since the platform's own directories are
// not something an app or an admin is expected to make — and refused when
// it names or resolves to anything outside the app's data directory. The
// bound source is the resolved path, so a link swapped in later cannot
// redirect the bind.
func (m *Manager) resolveMounts(app string, mounts []proto.AppMount, driver runtime.Driver) ([]runtime.Mount, error) {
	owner, chown := mountOwner(driver)
	out := make([]runtime.Mount, 0, len(mounts))
	for _, mount := range mounts {
		if !path.IsAbs(mount.Target) || path.Clean(mount.Target) != mount.Target || mount.Target == "/" {
			return nil, fmt.Errorf("mount target %q is not a clean absolute path", mount.Target)
		}
		if err := insideAppData(app, mount.Rel); err != nil {
			return nil, err
		}
		if m.cfg.StorageRoot == nil {
			return nil, errors.New("storages are not available on this agent")
		}
		root, err := m.cfg.StorageRoot(mount.StorageID)
		if err != nil {
			return nil, err
		}
		if !root.Ready || strings.TrimSpace(root.Dir) == "" {
			return nil, fmt.Errorf("storage %d is not ready on this node", mount.StorageID)
		}
		if !mount.ReadOnly && !root.Writable {
			return nil, fmt.Errorf("storage %d is read-only on this node", mount.StorageID)
		}
		var source string
		err = m.storageDo(mount.StorageID, "apps.mount", func() error {
			var err error
			// A read-only storage cannot get the directory; one that is
			// missing there fails below, when it is resolved.
			source, err = prepareDir(root.Dir, proto.AppDataRel(app), mount.Rel, root.Writable, owner, chown)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("storage %d directory %q: %w", mount.StorageID, mount.Rel, err)
		}
		out = append(out, runtime.Mount{Source: source, Target: mount.Target, ReadOnly: mount.ReadOnly})
	}
	return out, nil
}

func (m *Manager) storageDo(storageID uint, op string, fn func() error) error {
	if m.cfg.StorageDo == nil {
		return fn()
	}
	return m.cfg.StorageDo(storageID, op, mountTimeout, fn)
}

// mountOwner is the user the runtime runs containers as, when it is not the
// agent's own and the agent may hand directories to it.
func mountOwner(driver runtime.Driver) (runtime.MountOwner, bool) {
	provider, ok := driver.(runtime.MountOwnerProvider)
	if !ok || os.Geteuid() != 0 {
		return runtime.MountOwner{}, false
	}
	owner, err := provider.MountOwner()
	if err != nil || owner.Validate() != nil || owner.UID == 0 {
		return runtime.MountOwner{}, false
	}
	return owner, true
}

// insideAppData refuses a mount that does not name app's data directory or
// a directory below it: the platform binds nothing else of a storage.
func insideAppData(app, rel string) error {
	clean, err := proto.CleanStorageRel(rel)
	if err != nil {
		return err
	}
	base := proto.AppDataRel(app)
	if app == "" || path.Base(base) != app || (clean != base && !strings.HasPrefix(clean, base+"/")) {
		return fmt.Errorf("%q is not inside the data directory of app %q", rel, app)
	}
	return nil
}

// prepareDir resolves rel below root, creates what is missing (when create)
// and returns the resolved directory, which must lie inside the resolved
// root and inside the resolved base (the app's data directory).
func prepareDir(root, base, rel string, create bool, owner runtime.MountOwner, chown bool) (string, error) {
	clean, err := proto.CleanStorageRel(rel)
	if err != nil {
		return "", err
	}
	if clean == "" {
		return "", errors.New("an app mount must name a directory inside the storage, not its root")
	}
	abs, err := storagefiles.ResolveWithin(root, clean)
	if err != nil {
		return "", err
	}
	if create {
		created, err := mkdirAll(abs)
		if err != nil {
			return "", err
		}
		for _, dir := range created {
			// MkdirAll is subject to the umask; the contract is 0775 so the
			// app's user and the agent's group can both write.
			_ = os.Chmod(dir, 0o775)
			if chown {
				_ = os.Chown(dir, owner.UID, owner.GID)
			}
		}
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	within, err := filepath.Rel(realRoot, real)
	if err != nil || within == "." || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) || filepath.IsAbs(within) {
		return "", fmt.Errorf("%q resolves outside the storage", clean)
	}
	realBase, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(base)))
	if err != nil {
		return "", err
	}
	if below, err := filepath.Rel(realBase, real); err != nil || below == ".." || strings.HasPrefix(below, ".."+string(filepath.Separator)) || filepath.IsAbs(below) {
		return "", fmt.Errorf("%q resolves outside the app's data directory", clean)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a directory", clean)
	}
	return real, nil
}

// mkdirAll creates dir and its missing parents and returns those it created,
// outermost first.
func mkdirAll(dir string) ([]string, error) {
	var missing []string
	for p := dir; ; p = filepath.Dir(p) {
		if _, err := os.Lstat(p); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		missing = append([]string{p}, missing...)
		if filepath.Dir(p) == p {
			break
		}
	}
	if err := os.MkdirAll(dir, 0o775); err != nil {
		return nil, err
	}
	return missing, nil
}
