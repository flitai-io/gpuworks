package volumearchive

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// makeIfAllowed takes the result of making something that the kernel, or the
// container the test runs in, may refuse to make: overlayfs makes no whiteout,
// and root in an unprivileged container sets no trusted attribute. The copy is
// then checked without it.
func makeIfAllowed(t *testing.T, what string, err error) {
	t.Helper()
	if errors.Is(err, unix.EPERM) {
		t.Logf("not checked here, making it is not permitted: %s", what)
		return
	}
	must(t, err)
}

// facts is all a copy keeps of a tree, by name.
func facts(t *testing.T, dir string) map[string]string {
	t.Helper()
	out, names := map[string]string{}, map[uint64]string{}
	must(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		must(t, err)
		rel, _ := filepath.Rel(dir, path)
		if rel == "." {
			return nil
		}
		info, err := d.Info()
		must(t, err)
		st := info.Sys().(*syscall.Stat_t)
		fact := info.Mode().String() + " " + time.Unix(info.ModTime().Unix(), int64(info.ModTime().Nanosecond())).UTC().String()
		if info.Mode()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			must(t, err)
			fact = "-> " + target // a link has no time of its own here
		}
		fact += fmt.Sprintf(" %d:%d", st.Uid, st.Gid)
		if info.Mode().IsRegular() {
			raw, err := os.ReadFile(path)
			must(t, err)
			fact += " " + string(raw[:min(len(raw), 20)]) + " " + strings.Repeat("+", len(raw)%17)
			if first := names[st.Ino]; first != "" {
				fact += " same file as " + first
			}
			names[st.Ino] = rel
		}
		attributes, err := xattrs(path)
		must(t, err)
		out[rel] = fact + " " + fmt.Sprintf("%q", attributes)
		return nil
	}))
	return out
}

func tree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := time.Date(2020, 1, 2, 3, 4, 5, 678901234, time.UTC)
	at := func(rel string) string { return filepath.Join(dir, rel) }
	must(t, os.MkdirAll(at("env/bin"), 0o755))
	must(t, os.WriteFile(at("env/bin/tool"), []byte("#!/bin/sh\n"), 0o755))
	must(t, os.Chmod(at("env/bin/tool"), 0o755|fs.ModeSetgid))
	must(t, os.Link(at("env/bin/tool"), at("env/other name")))
	must(t, os.Symlink("bin/tool", at("env/link")))
	must(t, os.Symlink("/etc/passwd", at("outside")))
	must(t, os.Symlink("nowhere", at("dangling")))
	must(t, os.WriteFile(at("空 file\nwith a newline"), nil, 0o600))
	must(t, os.WriteFile(at("secret"), []byte("x"), 0o000))
	must(t, os.Chmod(at("secret"), 0o400))
	must(t, os.WriteFile(at(strings.Repeat("n", 200)), []byte("long name"), 0o640))
	must(t, unix.Mkfifo(at("pipe"), 0o622))
	makeIfAllowed(t, "a whiteout", unix.Mknod(at("env/gone"), unix.S_IFCHR, 0))
	if err := unix.Setxattr(at("env"), "user.note", []byte("a\x00b"), 0); err != nil {
		t.Logf("no extended attributes here: %v", err)
	}
	must(t, os.Mkdir(at("closed"), 0o755))
	must(t, os.WriteFile(at("closed/file"), []byte("in"), 0o644))
	must(t, os.Chtimes(at("closed/file"), old, old))
	must(t, os.Chtimes(at("env"), old, old))
	must(t, os.Chtimes(at("closed"), old, old))
	must(t, os.Chmod(at("closed"), 0o555))
	t.Cleanup(func() { _ = os.Chmod(at("closed"), 0o755) })
	return dir
}

func TestACopyIsTheSame(t *testing.T) {
	from, to := tree(t), t.TempDir()
	must(t, os.Chmod(from, 0o775|fs.ModeSetgid))
	if os.Getuid() == 0 {
		must(t, os.Chown(from, 1000, 1000))
		must(t, os.Chmod(from, 0o775|fs.ModeSetgid))
		// What only root can make: files of others, and a file's capabilities.
		must(t, os.Lchown(filepath.Join(from, "env/bin/tool"), 1234, 5678))
		must(t, os.Lchown(filepath.Join(from, "env/link"), 1111, 2222))
		must(t, os.Chmod(filepath.Join(from, "env/bin/tool"), 0o755|fs.ModeSetuid))
		must(t, os.Chown(filepath.Join(from, "closed"), 1003, 1004))
		makeIfAllowed(t, "an opaque directory", unix.Setxattr(filepath.Join(from, "env"), "trusted.overlay.opaque", []byte("y"), 0))
		makeIfAllowed(t, "a disk's device", unix.Mknod(filepath.Join(from, dockerDisk), unix.S_IFBLK|0o600, int(unix.Mkdev(8, 0))))
		capability := []byte{1, 0, 0, 2, 0, 4, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0} // cap_net_bind_service=ep
		makeIfAllowed(t, "a file's capabilities", unix.Setxattr(filepath.Join(from, "secret"), "security.capability", capability, 0))
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(to, "closed"), 0o755) })
	var archive bytes.Buffer
	wrote, err := Write(context.Background(), &archive, from)
	must(t, err)
	must(t, os.Chmod(to, 0o700))
	laid, err := Extract(context.Background(), &archive, to)
	must(t, err)
	a, err := os.Stat(from)
	must(t, err)
	b, err := os.Stat(to)
	must(t, err)
	if a.Mode() != b.Mode() || !a.ModTime().Equal(b.ModTime()) || b.Sys().(*syscall.Stat_t).Uid != a.Sys().(*syscall.Stat_t).Uid {
		t.Errorf("the volume's own directory is %v %v, was %v %v", b.Mode(), b.ModTime(), a.Mode(), a.ModTime())
	}
	if wrote != laid || wrote.Entries == 0 {
		t.Errorf("wrote %+v, laid out %+v", wrote, laid)
	}
	want, got := facts(t, from), facts(t, to)
	delete(want, dockerDisk)
	for name, fact := range want {
		if got[name] != fact {
			t.Errorf("%q\n is %s\nwas %s", name, got[name], fact)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d entries became %d", len(want), len(got))
	}
}

func TestHolesStayHoles(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	f, err := os.Create(filepath.Join(from, "sparse"))
	must(t, err)
	const size = 256<<20 + 3
	must(t, f.Truncate(size))
	_, err = f.WriteAt([]byte("middle"), 100<<20+5)
	must(t, err)
	must(t, f.Close())
	r, w := io.Pipe()
	go func() { _, err := Write(context.Background(), w, from); w.CloseWithError(err) }()
	_, err = Extract(context.Background(), r, to)
	must(t, err)
	info, err := os.Stat(filepath.Join(to, "sparse"))
	must(t, err)
	if used := info.Sys().(*syscall.Stat_t).Blocks * 512; info.Size() != size || used > 1<<20 {
		t.Errorf("the copy is %d bytes and takes %d", info.Size(), used)
	}
	g, err := os.Open(filepath.Join(to, "sparse"))
	must(t, err)
	defer g.Close()
	buf := make([]byte, 6)
	_, err = g.ReadAt(buf, 100<<20+5)
	must(t, err)
	if string(buf) != "middle" {
		t.Errorf("the data between the holes became %q", buf)
	}
}

func TestWhatIsLeftOut(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	must(t, os.WriteFile(filepath.Join(from, "kept"), []byte("k"), 0o644))
	must(t, os.MkdirAll(filepath.Join(from, "lost+found/x"), 0o755))
	must(t, os.MkdirAll(filepath.Join(from, "sub/lost+found"), 0o755))
	t.Chdir(from) // a socket's path is short
	l, err := net.Listen("unix", "socket")
	must(t, err)
	defer l.Close()
	var archive bytes.Buffer
	_, err = Write(context.Background(), &archive, from, "lost+found")
	must(t, err)
	_, err = Extract(context.Background(), &archive, to)
	must(t, err)
	got := facts(t, to)
	if len(got) != 3 || got["kept"] == "" || got["sub/lost+found"] == "" {
		t.Errorf("laid out %v", got)
	}
}

func TestABrokenStreamIsAnError(t *testing.T) {
	var archive bytes.Buffer
	_, err := Write(context.Background(), &archive, tree(t))
	must(t, err)
	if _, err := Extract(context.Background(), bytes.NewReader(archive.Bytes()[:archive.Len()/2]), t.TempDir()); err == nil {
		t.Error("half an archive was taken for a whole one")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Write(ctx, io.Discard, tree(t)); err == nil {
		t.Error("a canceled copy went on")
	}
	if _, err := Extract(ctx, &archive, t.TempDir()); err == nil {
		t.Error("a canceled copy went on")
	}
}

// The archive comes from another node: whatever it says, nothing is made or
// changed outside the volume.
func TestNothingIsLaidOutsideTheVolume(t *testing.T) {
	outside := t.TempDir()
	must(t, os.WriteFile(filepath.Join(outside, "victim"), []byte("safe"), 0o644))
	link := &tar.Header{Typeflag: tar.TypeSymlink, Name: "out", Linkname: outside, Mode: 0o777}
	for name, headers := range map[string][]*tar.Header{
		"parent":            {{Typeflag: tar.TypeReg, Name: "../made", Mode: 0o644}},
		"absolute":          {{Typeflag: tar.TypeReg, Name: outside + "/made", Mode: 0o644}},
		"through a link":    {link, {Typeflag: tar.TypeReg, Name: "out/made", Mode: 0o644}},
		"directory":         {link, {Typeflag: tar.TypeDir, Name: "out/made/", Mode: 0o755}},
		"fifo":              {link, {Typeflag: tar.TypeFifo, Name: "out/made", Mode: 0o644}},
		"hard link":         {link, {Typeflag: tar.TypeLink, Name: "mine", Linkname: "out/victim"}},
		"over what it made": {link, {Typeflag: tar.TypeReg, Name: "out", Mode: 0o644}},
		"whiteout":          {link, {Typeflag: tar.TypeChar, Name: "out/made"}},
		"device":            {{Typeflag: tar.TypeChar, Name: "null", Devmajor: 1, Devminor: 3, Mode: 0o666}},
	} {
		t.Run(name, func(t *testing.T) {
			var archive bytes.Buffer
			tw := tar.NewWriter(&archive)
			for _, h := range headers {
				h.Uid, h.Gid = os.Getuid(), os.Getgid()
				must(t, tw.WriteHeader(h))
			}
			must(t, tw.Close())
			if _, err := Extract(context.Background(), &archive, t.TempDir()); err == nil {
				t.Error("it was laid out")
			}
			left, err := os.ReadDir(outside)
			must(t, err)
			if len(left) != 1 {
				t.Errorf("outside the volume there is now %v", left)
			}
		})
	}
}
