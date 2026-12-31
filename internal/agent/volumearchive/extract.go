package volumearchive

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// Extract lays an archive of Write out as dir, which must be there, empty. No
// entry reaches outside dir: every name is resolved below it (os.Root). An
// error leaves what was laid out so far for the caller to remove.
func Extract(ctx context.Context, r io.Reader, dir string) (Summary, error) {
	var sum Summary
	root, err := os.OpenRoot(dir)
	if err != nil {
		return sum, err
	}
	defer root.Close()
	tr := tar.NewReader(contextReader{ctx, r})
	// Directories are settled last: one may be read-only, and each file made in
	// it changes its time.
	var dirs []*tar.Header
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return sum, err
		}
		name := path.Clean(h.Name)
		if err := lay(root, tr, h, name); err != nil {
			return sum, fmt.Errorf("%s: %w", name, err)
		}
		sum.Entries++
		switch h.Typeflag {
		case tar.TypeReg:
			sum.Bytes += h.Size
		case tar.TypeDir:
			dirs = append(dirs, h)
		}
	}
	for _, h := range slices.Backward(dirs) {
		if err := settleDir(root, h); err != nil {
			return sum, fmt.Errorf("%s: %w", h.Name, err)
		}
	}
	return sum, nil
}

func lay(root *os.Root, r io.Reader, h *tar.Header, name string) error {
	switch h.Typeflag {
	case tar.TypeLink:
		return root.Link(path.Clean(h.Linkname), name)
	case tar.TypeSymlink:
		if err := root.Symlink(h.Linkname, name); err != nil {
			return err
		}
		return root.Lchown(name, h.Uid, h.Gid)
	case tar.TypeDir:
		if name == "." {
			return nil // dir itself, settled with the others
		}
		return root.Mkdir(name, 0o700)
	case tar.TypeReg:
		// Settled through the open file, which nothing can swap for another.
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		err = writeSparse(f, r, h.Size)
		return errors.Join(err, settle(f, h), f.Close(), root.Chtimes(name, h.ModTime, h.ModTime))
	case tar.TypeFifo, tar.TypeChar:
		special := mkfifoIn
		if h.Typeflag == tar.TypeChar {
			if h.Devmajor != 0 || h.Devminor != 0 {
				return fmt.Errorf("device %d:%d", h.Devmajor, h.Devminor)
			}
			special = whiteoutIn
		}
		if err := makeSpecial(root, name, special); err != nil {
			return err
		}
		return errors.Join(root.Lchown(name, h.Uid, h.Gid), root.Chmod(name, permissions(h)), root.Chtimes(name, h.ModTime, h.ModTime))
	}
	return fmt.Errorf("unexpected kind of entry %q", h.Typeflag)
}

func settleDir(root *os.Root, h *tar.Header) error {
	name := path.Clean(h.Name)
	d, err := root.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(settle(d, h), d.Close(), root.Chtimes(name, h.ModTime, h.ModTime))
}

// settle gives f its owner, attributes and mode, in this order: a change of
// owner takes the setuid bit and a file's capabilities away.
func settle(f *os.File, h *tar.Header) error {
	if err := f.Chown(h.Uid, h.Gid); err != nil {
		return err
	}
	if err := f.Chmod(permissions(h)); err != nil {
		return err
	}
	for key, value := range h.PAXRecords {
		name, ok := strings.CutPrefix(key, xattrRecord)
		if !ok || !carried(name) {
			continue
		}
		if err := unix.Fsetxattr(int(f.Fd()), name, []byte(value), 0); err != nil {
			return fmt.Errorf("extended attribute %s: %w", name, err)
		}
	}
	return nil
}

func permissions(h *tar.Header) fs.FileMode {
	return h.FileInfo().Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
}

func makeSpecial(root *os.Root, name string, special func(*os.File, string) error) error {
	parent, err := root.Open(path.Dir(name))
	if err != nil {
		return err
	}
	defer parent.Close()
	return special(parent, path.Base(name))
}

// hole is the smallest run of zeros left unwritten.
const hole = 64 << 10

var zeros [hole]byte

// writeSparse copies size bytes of r to f and leaves runs of zeros as holes,
// so that a sparse file does not fill the volume it is copied to.
func writeSparse(f *os.File, r io.Reader, size int64) error {
	buf := make([]byte, hole)
	for at := int64(0); at < size; {
		n, err := io.ReadFull(r, buf[:min(hole, size-at)])
		if err != nil {
			return err
		}
		if !bytes.Equal(buf[:n], zeros[:n]) {
			if _, err := f.WriteAt(buf[:n], at); err != nil {
				return err
			}
		}
		at += int64(n)
	}
	return f.Truncate(size)
}
