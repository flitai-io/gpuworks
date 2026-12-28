// Package dirsize measures the disk space a directory tree takes.
package dirsize

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"syscall"
)

// Bytes is the space the files below dir take: allocated blocks, so a sparse
// file counts what it occupies, and each inode once. No symbolic link is
// followed. A file that vanishes during the walk is left out: the tree may be
// in use. It stops when ctx ends.
func Bytes(ctx context.Context, dir string) (int64, error) {
	var total int64
	seen := map[[2]uint64]bool{}
	err := filepath.WalkDir(dir, func(name string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var info fs.FileInfo
		if err == nil {
			info, err = entry.Info()
		}
		if err != nil {
			if name != dir && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			total += info.Size()
			return nil
		}
		key := [2]uint64{uint64(st.Dev), uint64(st.Ino)}
		if !seen[key] {
			seen[key] = true
			total += int64(st.Blocks) * 512
		}
		return nil
	})
	return total, err
}
