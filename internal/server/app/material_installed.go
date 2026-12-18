//go:build linux && dqlite

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/memberdata"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// errMaterialNotInstalled marks a replicated consumer path or parent directory
// that has not been materialized on disk yet. A file or directory that exists
// with the wrong type, size or bytes, or a ReceiveCheckOnly file that is never
// materialized by replication, is never this.
var errMaterialNotInstalled = errors.New("material consumer path is not installed yet")

// materialNotInstalled reports whether every cause of err is a replicated
// consumer path that has not been materialized yet.
func materialNotInstalled(err error) bool {
	if every, joined := store.EveryBranch(err, materialNotInstalled); joined {
		return every
	}
	return errors.Is(err, errMaterialNotInstalled)
}

// checkInstalledMaterialManifest is a read-only check of the receiver's
// business paths. The caller separately verifies current membership, the
// manifest pointer, and all content-addressed replicas before and after it.
// A valid replica by itself is not proof that its consumer can read the file.
func checkInstalledMaterialManifest(ctx context.Context, receiver *materialReceiver, manifest materialManifest) (result error) {
	return checkInstalledMaterialManifestWithProgress(ctx, receiver, manifest, nil)
}

func checkInstalledMaterialManifestWithProgress(ctx context.Context, receiver *materialReceiver, manifest materialManifest, progress func() error) (result error) {
	if receiver == nil || filepath.Base(receiver.root) != "material-replicas" {
		return errors.New("installed material check requires a managed receiver")
	}
	dataDir := filepath.Dir(receiver.root)
	target, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	parents := newInstalledParentRoots()
	defer func() { result = errors.Join(result, parents.close(), target.Close(), ctx.Err()) }()
	if err := checkMaterialDataRoot(dataDir, target); err != nil {
		return err
	}
	for _, file := range manifest.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !validMaterialConsumerPath(file.Class, file.Path) || !validMaterialDigest(file.SHA256) || file.Bytes <= 0 || file.Bytes > maxMaterialReplicaBytes {
			return errors.New("installed material check received an invalid manifest entry")
		}
		if tier, _ := memberdata.TierOf(file.Class); tier != memberdata.TierTrustRoot {
			return fmt.Errorf("installed material check received %s, which is not a trust root", file.Class)
		}
		receive, _ := memberdata.ReceiveOf(file.Class)
		switch receive {
		case memberdata.ReceiveOwnIdentity:
			// Member identity belongs to this receiver, not to the source.
			continue
		case memberdata.ReceiveCheckOnly:
			parentRoot, base, err := parents.resolve(target, file.Path)
			if err != nil {
				return err
			}
			cachePath := filepath.Join(dataDir, filepath.FromSlash(file.Path))
			if err := verifyRootMaterialAt(ctx, parentRoot, base, cachePath, file.SHA256, file.Bytes); err != nil {
				return fmt.Errorf("installed %s material %s differs: %w", file.Class, file.Path, err)
			}
		case memberdata.ReceiveFile:
			parentRoot, base, err := parents.resolve(target, file.Path)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("%w: %v", errMaterialNotInstalled, err)
				}
				return err
			}
			cachePath := filepath.Join(dataDir, filepath.FromSlash(file.Path))
			if err := verifyRootMaterialAt(ctx, parentRoot, base, cachePath, file.SHA256, file.Bytes); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("installed %s material %s: %w (%v)", file.Class, file.Path, errMaterialNotInstalled, err)
				}
				if file.Path == sshHostKeysMaterialPath && isInstalledSSHHostKeysTOFUAppend(ctx, target, receiver.root, file) {
					// ADR 0148 decision 1: local ssh-hostkeys.json preserves every
					// published binding unchanged and only appends new host keys.
				} else {
					return fmt.Errorf("installed %s material %s differs: %w", file.Class, file.Path, err)
				}
			}
		default:
			return fmt.Errorf("unknown installed material class %q", file.Class)
		}
		if progress != nil {
			if err := errors.Join(parents.verifyUnchanged(target), checkMaterialDataRoot(dataDir, target)); err != nil {
				return err
			}
			if err := completedMaterialInstallationStage(ctx, progress); err != nil {
				return err
			}
		}
	}
	return errors.Join(ctx.Err(), parents.verifyUnchanged(target), checkMaterialDataRoot(dataDir, target))
}

// installedParentRoots caches verified plain parent directories across files
// in a single checkInstalledMaterialManifestWithProgress pass so repeated
// files under "." or the same subdirectory do not re-walk and Lstat every
// ancestor per file. Each opened parent is pinned by directory fd during reads
// and re-verified against target before the pass completes or reports progress.
type installedParentRoots struct {
	ancestors map[string]os.FileInfo
	roots     map[string]*os.Root
}

func newInstalledParentRoots() *installedParentRoots {
	return &installedParentRoots{
		ancestors: make(map[string]os.FileInfo),
		roots:     make(map[string]*os.Root),
	}
}

func (p *installedParentRoots) resolve(target *os.Root, name string) (*os.Root, string, error) {
	parent := path.Dir(name)
	if parent == "." {
		// "." is already identity-checked by checkMaterialDataRoot at entry and exit.
		return target, name, nil
	}
	base := path.Base(name)
	if root, ok := p.roots[parent]; ok {
		return root, base, nil
	}
	current := "."
	for _, part := range strings.Split(parent, "/") {
		current = path.Join(current, part)
		if _, ok := p.ancestors[current]; ok {
			continue
		}
		info, err := target.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", err
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, "", errors.New("installed material parent is not a plain directory")
		}
		p.ancestors[current] = info
	}
	root, err := openPlainMaterialDirectory(target, parent)
	if err != nil {
		return nil, "", err
	}
	p.roots[parent] = root
	return root, base, nil
}

func (p *installedParentRoots) verifyUnchanged(target *os.Root) error {
	for dir, initial := range p.ancestors {
		after, err := target.Lstat(dir)
		if err != nil || !after.IsDir() || after.Mode()&os.ModeSymlink != 0 || !os.SameFile(initial, after) {
			return errors.New("installed material parent identity changed")
		}
	}
	return nil
}

func (p *installedParentRoots) close() error {
	var err error
	for dir, root := range p.roots {
		err = errors.Join(err, root.Close())
		delete(p.roots, dir)
	}
	return err
}

func checkMaterialExistingParent(root *os.Root, name string) error {
	parent := path.Dir(name)
	if parent == "." {
		return nil
	}
	current := "."
	for _, part := range strings.Split(parent, "/") {
		current = path.Join(current, part)
		info, err := root.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("installed material parent is not a plain directory")
		}
	}
	return nil
}
