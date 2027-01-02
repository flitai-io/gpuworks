//go:build linux

package liveexpand

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// StageDirectoryAtomically creates a temporary directory under parentDir,
// writes every entry in files with mode 0600 and fsync, syncs the staging
// directory, renames it to targetDir with RENAME_NOREPLACE, and syncs
// parentDir. Failed staging directories are retained for diagnosis.
func StageDirectoryAtomically(ctx context.Context, parentDir, tempPrefix, targetDir string, files map[string][]byte) error {
	stage, err := os.MkdirTemp(parentDir, tempPrefix)
	if err != nil {
		return err
	}
	for name, data := range files {
		if err := WritePrivateFile(filepath.Join(stage, name), data); err != nil {
			return err
		}
	}
	if err := SyncDir(stage); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, targetDir, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	return SyncDir(parentDir)
}

// WritePrivateFile creates path exclusively with mode 0600, writes data, and
// syncs the file before closing it.
func WritePrivateFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	return errors.Join(writeErr, file.Sync(), file.Close())
}

// SyncDir fsyncs a directory descriptor.
func SyncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// ReadFilePair reads two files under dir (for example server.pem and server.key).
func ReadFilePair(dir, first, second string) ([]byte, []byte, error) {
	a, err := os.ReadFile(filepath.Join(dir, first))
	if err != nil {
		return nil, nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, second))
	if err != nil {
		return nil, nil, err
	}
	return a, b, nil
}

// IsClusterMemberDataDir reports whether dataDir holds a control-plane cluster
// member's enrollment identity (initialized seed or joined member).
func IsClusterMemberDataDir(dataDir string) bool {
	for _, rel := range []string{filepath.Join("cluster-enrollment", "config.json"), filepath.Join("gpuworks.db.join", "config.json")} {
		if _, err := os.Stat(filepath.Join(dataDir, rel)); err == nil {
			return true
		}
	}
	return false
}
