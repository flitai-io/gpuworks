package selfinstall

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

// coldBackupExcludedDirs are the large, cacheable directories under the data
// directory omitted from a cold backup archive. Restoring a cold backup leaves
// these directories on disk untouched.
var coldBackupExcludedDirs = map[string]bool{
	"images":           true,
	"catalog-packages": true,
}

// preflightColdBackup validates the --cold-backup target path before the
// service is stopped or any file is modified. It returns the normalized
// absolute path to write.
func (i *Installer) preflightColdBackup(raw string, hasExisting bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !hasExisting {
		return "", fmt.Errorf("--cold-backup requires an existing installation; nothing was changed")
	}
	path := absolutePath(ExpandHome(raw))
	if path == "" || path == "/" {
		return "", fmt.Errorf("invalid --cold-backup path %q; nothing was changed", raw)
	}
	if pathWithin(i.layout.DataDir, path) {
		return "", fmt.Errorf("--cold-backup path %s must be outside the data directory %s; nothing was changed", path, i.layout.DataDir)
	}
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("--cold-backup target %s already exists; choose a new path; nothing was changed", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("check --cold-backup target %s: %w; nothing was changed", path, err)
	}
	parent := filepath.Dir(path)
	info, err := os.Stat(parent)
	if err != nil {
		return "", fmt.Errorf("--cold-backup directory %s is not accessible: %w; nothing was changed", parent, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("--cold-backup parent %s is not a directory; nothing was changed", parent)
	}
	// Resolve symlinks on both DataDir and parent so a symlinked <dir>/data or
	// symlinked parent cannot bypass pathWithin and recursively self-archive.
	if realData, err := filepath.EvalSymlinks(i.layout.DataDir); err == nil {
		if realParent, err := filepath.EvalSymlinks(parent); err == nil {
			realTarget := filepath.Join(realParent, filepath.Base(path))
			if pathWithin(realData, realTarget) {
				return "", fmt.Errorf("--cold-backup path %s resolves inside the data directory %s; nothing was changed", path, realData)
			}
		}
	}
	// Verify the target directory is writable before stopping the service.
	probe, err := os.CreateTemp(parent, ".gpuworks-cold-backup-probe*")
	if err != nil {
		return "", fmt.Errorf("--cold-backup directory %s is not writable: %w; nothing was changed", parent, err)
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)
	if i.deps.FreeBytes != nil {
		need, err := i.coldBackupBytes()
		if err != nil {
			return "", fmt.Errorf("measure data for --cold-backup: %w; nothing was changed", err)
		}
		if free, err := i.deps.FreeBytes(parent); err == nil && free < need {
			return "", fmt.Errorf("--cold-backup needs %d bytes in %s, %d are free; nothing was changed", need, parent, free)
		}
	}
	return path, nil
}

// resolveColdBackupDataRoot returns the resolved directory path to walk for
// i.layout.DataDir. Because <dir>/data may be a symlink to another filesystem
// (docs/reference/install-layout.md), resolving symlinks before filepath.WalkDir
// ensures both size estimation and archiving descend into the real directory
// rather than archiving a single symlink entry and silently skipping all data.
func (i *Installer) resolveColdBackupDataRoot() (string, bool, error) {
	info, err := os.Stat(i.layout.DataDir)
	if errors.Is(err, os.ErrNotExist) {
		if linfo, lerr := os.Lstat(i.layout.DataDir); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			return "", false, fmt.Errorf("data path %s is a broken symlink", i.layout.DataDir)
		}
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.IsDir() {
		return "", false, fmt.Errorf("data path %s is not a directory", i.layout.DataDir)
	}
	root, err := filepath.EvalSymlinks(i.layout.DataDir)
	if err != nil {
		return "", false, err
	}
	return root, true, nil
}

// coldBackupBytes returns the uncompressed byte size of the files a cold backup
// will archive (conservative estimate for free-space preflight).
func (i *Installer) coldBackupBytes() (uint64, error) {
	var total uint64
	for _, file := range []string{i.layout.Binary(), i.layout.helperPath(), i.layout.ConfigPath()} {
		if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() {
			total += uint64(info.Size())
		}
	}
	dataRoot, exists, err := i.resolveColdBackupDataRoot()
	if err != nil || !exists {
		return total, err
	}
	err = filepath.WalkDir(dataRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dataRoot {
			return nil
		}
		rel, err := filepath.Rel(dataRoot, path)
		if err != nil {
			return err
		}
		top := strings.SplitN(rel, string(filepath.Separator), 2)[0]
		if d.IsDir() && rel == top && coldBackupExcludedDirs[top] {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			if info, statErr := d.Info(); statErr == nil {
				total += uint64(info.Size())
			}
		}
		return nil
	})
	return total, err
}

// createColdBackup writes a complete cold backup tar.gz archive of the stopped
// installation: the installed binary, optional database helper, server.yaml,
// and the entire data directory (excluding images/ and catalog-packages/). The
// archive layout matches the manual `tar -czf` layout so standard extraction
// restores it directly.
func (i *Installer) createColdBackup(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if present, err := i.layout.hasReplica(); err != nil {
		return err
	} else if present {
		release, err := i.holdReplica()
		if err != nil {
			return err
		}
		defer release()
	}
	parent := filepath.Dir(path)
	tmp, err := os.CreateTemp(parent, filepath.Base(path)+".part*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	// Cold backups hold master.key and all databases; restrict to owner only.
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	at := i.deps.now().UTC()
	// Cold backups run while the service is stopped; BestSpeed with a 256 KiB
	// output buffer cuts stop-window compression time by 3-5x on ~100 MiB
	// server binaries while keeping standard tar.gz output.
	bw := bufio.NewWriterSize(tmp, 256<<10)
	gz, err := gzip.NewWriterLevel(bw, gzip.BestSpeed)
	if err != nil {
		tmp.Close()
		return err
	}
	tw := tar.NewWriter(gz)

	topFiles := []struct {
		src, name string
	}{
		{i.layout.Binary(), binaryName},
		{i.layout.helperPath(), helperName},
		{i.layout.ConfigPath(), serverconfig.FileName},
	}
	for _, tf := range topFiles {
		if err := addColdBackupFile(tw, tf.src, tf.name, at); err != nil {
			tw.Close()
			gz.Close()
			tmp.Close()
			return err
		}
	}
	if err := i.addColdBackupDataDir(ctx, tw); err != nil {
		tw.Close()
		gz.Close()
		tmp.Close()
		return err
	}
	if err := tw.Close(); err != nil {
		gz.Close()
		tmp.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		tmp.Close()
		return err
	}
	if err := bw.Flush(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := publishColdBackupNoOverwrite(tmpName, path); err != nil {
		return err
	}
	return syncDir(parent)
}

// publishColdBackupNoOverwrite publishes tmpName at path without overwriting
// an existing target. os.Link fails atomically with EEXIST when path already
// exists; filesystems that disallow hard links fall back to Lstat + Rename.
func publishColdBackupNoOverwrite(tmpName, path string) error {
	if err := os.Link(tmpName, path); err == nil {
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("--cold-backup target %s appeared while writing; refusing to overwrite", path)
	} else if !errors.Is(err, syscall.EPERM) && !errors.Is(err, syscall.EOPNOTSUPP) && !errors.Is(err, syscall.EXDEV) && !errors.Is(err, syscall.ENOSYS) {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("--cold-backup target %s appeared while writing; refusing to overwrite", path)
	}
	return os.Rename(tmpName, path)
}

func addColdBackupFile(tw *tar.Writer, src, name string, fallbackMod time.Time) error {
	info, err := os.Stat(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	hdr, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	hdr.Name = name
	if hdr.ModTime.IsZero() {
		hdr.ModTime = fallbackMod
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(tw, f)
	return err
}

func (i *Installer) addColdBackupDataDir(ctx context.Context, tw *tar.Writer) error {
	dataRoot, exists, err := i.resolveColdBackupDataRoot()
	if err != nil || !exists {
		return err
	}
	// Always prefix the archived data tree with "data" (matching backup.go) so
	// custom --data directories whose basename is "gpuworks" never collide with
	// the top-level binary entry in the tar archive.
	const dataBase = "data"
	return filepath.WalkDir(dataRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(dataRoot, path)
		if err != nil {
			return err
		}
		var archivePath string
		if rel == "." {
			archivePath = dataBase + "/"
		} else {
			top := strings.SplitN(rel, string(filepath.Separator), 2)[0]
			if d.IsDir() && rel == top && coldBackupExcludedDirs[top] {
				return filepath.SkipDir
			}
			archivePath = filepath.ToSlash(filepath.Join(dataBase, rel))
			if d.IsDir() {
				archivePath += "/"
			}
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		var linkTarget string
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err = os.Readlink(path)
			if err != nil {
				return err
			}
		} else if !info.IsDir() && !info.Mode().IsRegular() {
			// Skip sockets/FIFOs/devices inside the data directory.
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, linkTarget)
		if err != nil {
			return err
		}
		hdr.Name = archivePath
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
}
