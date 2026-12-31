// Package volumearchive writes the files of a compute container's data volume
// as one tar stream and lays them out again on another node, as they were:
// owners, modes, times, symbolic and hard links, extended attributes, and
// holes in files. Nothing may write to the volume meanwhile.
package volumearchive

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// xattrRecord prefixes an extended attribute among a header's PAX records, as
// GNU tar and bsdtar have it.
const xattrRecord = "SCHILY.xattr."

// Summary counts what was written or laid out; the two sides of a copy agree.
type Summary struct {
	Entries int64 `json:"entries"`
	Bytes   int64 `json:"bytes"` // of regular files
}

// dockerDisk is a block device Docker keeps below its data directory, which a
// privileged container has on its volume.
const dockerDisk = "backingFsBlockDev"

// isWhiteout tells the mark of the overlay file system for a file that a layer
// deletes from any device: it opens none, and an image is wrong without it.
func isWhiteout(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode()&fs.ModeCharDevice != 0 && st.Rdev == 0
}

type inode struct{ dev, ino uint64 }

// Write archives dir, itself as "./", leaving out the top-level names in skip.
// Sockets are left out, which mean nothing without the process that listens, and
// Docker's note of the disk it is on, which it makes anew where it starts.
func Write(ctx context.Context, w io.Writer, dir string, skip ...string) (Summary, error) {
	var sum Summary
	left := map[string]bool{}
	for _, name := range skip {
		left[name] = true
	}
	first := map[inode]string{} // of files with several names, the one archived
	tw := tar.NewWriter(w)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if left[rel] {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Mode()&fs.ModeSocket != 0 {
			return err
		}
		if d.Name() == dockerDisk && info.Mode().Type() == fs.ModeDevice {
			return nil
		}
		if info.Mode()&fs.ModeDevice != 0 && !isWhiteout(info) {
			return fmt.Errorf("%s is a device, which a volume does not carry to another node", rel)
		}
		n, err := writeEntry(ctx, tw, path, rel, info, first)
		sum.Entries++
		sum.Bytes += n
		return err
	})
	return sum, errors.Join(err, closeIf(err == nil, tw))
}

func closeIf(ok bool, tw *tar.Writer) error {
	if !ok {
		return nil // a trailer would make a broken archive look whole
	}
	return tw.Close()
}

func writeEntry(ctx context.Context, tw *tar.Writer, path, rel string, info fs.FileInfo, first map[inode]string) (int64, error) {
	target := ""
	if info.Mode()&fs.ModeSymlink != 0 {
		var err error
		if target, err = os.Readlink(path); err != nil {
			return 0, err
		}
	}
	h, err := tar.FileInfoHeader(info, target)
	if err != nil {
		return 0, err
	}
	h.Name, h.Format = rel, tar.FormatPAX
	h.Uname, h.Gname = "", "" // the numbers count; the nodes' names are not the container's
	h.AccessTime = h.ModTime
	h.ChangeTime = h.ModTime
	if info.IsDir() {
		h.Name += "/" // "./" for dir itself
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && info.Mode().IsRegular() && st.Nlink > 1 {
		id := inode{uint64(st.Dev), st.Ino}
		if name, seen := first[id]; seen {
			h.Typeflag, h.Linkname, h.Size = tar.TypeLink, name, 0
			return 0, tw.WriteHeader(h)
		}
		first[id] = rel
	}
	if h.PAXRecords, err = xattrs(path); err != nil {
		return 0, fmt.Errorf("extended attributes of %s: %w", rel, err)
	}
	if err := tw.WriteHeader(h); err != nil || !info.Mode().IsRegular() {
		return 0, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n, err := io.CopyN(tw, contextReader{ctx, f}, h.Size)
	if errors.Is(err, io.EOF) {
		return n, fmt.Errorf("%s became shorter while it was copied", rel)
	}
	return n, err
}

// xattrs are the extended attributes of path itself. A file system without
// them has none.
func xattrs(path string) (map[string]string, error) {
	names, err := readXattr(func(buf []byte) (int, error) { return unix.Llistxattr(path, buf) })
	if errors.Is(err, unix.ENOTSUP) || len(names) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for name := range strings.SplitSeq(strings.TrimSuffix(string(names), "\x00"), "\x00") {
		if !carried(name) {
			continue
		}
		value, err := readXattr(func(buf []byte) (int, error) { return unix.Lgetxattr(path, name, buf) })
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[xattrRecord+name] = string(value)
	}
	return out, nil
}

// carried tells what belongs to the file from what the node put on it, such
// as an SELinux label.
func carried(name string) bool {
	switch name {
	case "security.capability", "trusted.overlay.opaque", "trusted.overlay.redirect": // the last two belong to an image's layers
		return true
	}
	return strings.HasPrefix(name, "user.") || strings.HasPrefix(name, "system.posix_acl_")
}

func readXattr(read func([]byte) (int, error)) ([]byte, error) {
	for {
		size, err := read(nil)
		if err != nil || size == 0 {
			return nil, err
		}
		buf := make([]byte, size)
		n, err := read(buf)
		if errors.Is(err, unix.ERANGE) {
			continue // it grew in between
		}
		return buf[:max(n, 0)], err
	}
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
