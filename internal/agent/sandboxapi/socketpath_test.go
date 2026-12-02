package sandboxapi

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// longState is a state directory whose sandbox socket path does not fit a
// unix socket: binding it fails with "invalid argument".
func longState(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), strings.Repeat("s", 90))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// shortBase is a base directory of the test's with a short path, as /run
// and /tmp have.
func shortBase(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "gwsb-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// withBases points the short private directories at bases of the test's.
func withBases(t *testing.T, bases ...string) {
	t.Helper()
	old := shortBases
	shortBases = func() []string { return bases }
	t.Cleanup(func() { shortBases = old })
}

// A state directory too long for a socket path puts the socket in a short
// private directory of the agent's: it binds and serves, the directory is
// 0700 and the instance's in it 0755 with a 0666 socket, the same one is
// used when the endpoint starts again, and Stop removes both.
func TestALongStateDirectoryBindsInAShortPrivateDirectory(t *testing.T) {
	base := shortBase(t)
	withBases(t, "", "relative", base)
	fd := newFakeDocker(t)
	state := longState(t)
	long := filepath.Join(state, "sandbox", appA, SocketName)
	if err := os.MkdirAll(filepath.Dir(long), 0o755); err != nil {
		t.Fatal(err)
	}
	if ln, err := net.Listen("unix", long); err == nil {
		ln.Close()
		t.Fatalf("a %d-byte socket path binds: the test proves nothing", len(long))
	}
	p := New(state, fd.socket, &fakePuller{}, nil).(*provider)
	dir, err := p.Start(appA, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop(appA) })
	root := filepath.Dir(dir)
	if filepath.Dir(root) != base || !strings.HasPrefix(filepath.Base(root), "gpuworks-sb-") {
		t.Fatalf("socket dir %s is not in a private directory under %s", dir, base)
	}
	sock := filepath.Join(dir, SocketName)
	if len(sock) > maxSocketPath {
		t.Fatalf("socket path %s is %d bytes", sock, len(sock))
	}
	newClient(t, sock).mustCall(http.MethodGet, "/_ping", nil, http.StatusOK)
	for path, want := range map[string]os.FileMode{root: 0o700, dir: 0o755, sock: 0o666} {
		info, err := os.Lstat(path)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s: mode %v, want %v (%v)", path, info.Mode().Perm(), want, err)
		}
	}
	if again, err := p.Start(appA, nil); err != nil || again != dir {
		t.Fatalf("running endpoint started again at %q, %v", again, err)
	}
	if err := p.Stop(appA); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("private directory left after Stop: %v", err)
	}
	restarted, err := p.Start(appA, nil)
	if err != nil || restarted != dir {
		t.Fatalf("restarted endpoint at %q, want %q: %v", restarted, dir, err)
	}
	newClient(t, sock).mustCall(http.MethodGet, "/_ping", nil, http.StatusOK)
}

// Two instances of one agent, and the same instance of two agents on one
// host, never share a socket directory; a state directory whose path fits
// keeps its socket where it always was.
func TestShortSocketDirectoriesNeverCollide(t *testing.T) {
	base := shortBase(t)
	withBases(t, base)
	fd := newFakeDocker(t)
	one := New(longState(t), fd.socket, &fakePuller{}, nil).(*provider)
	two := New(longState(t), fd.socket, &fakePuller{}, nil).(*provider)
	dirs := map[string]string{}
	for name, start := range map[string]func() (string, error){
		"one/A": func() (string, error) { return one.Start(appA, nil) },
		"one/B": func() (string, error) { return one.Start(appB, nil) },
		"two/A": func() (string, error) { return two.Start(appA, nil) },
	} {
		dir, err := start()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for other, seen := range dirs {
			if seen == dir {
				t.Fatalf("%s and %s share %s", name, other, dir)
			}
		}
		dirs[name] = dir
		newClient(t, filepath.Join(dir, SocketName)).mustCall(http.MethodGet, "/_ping", nil, http.StatusOK)
	}
	t.Cleanup(func() { _ = one.Stop(appA); _ = one.Stop(appB); _ = two.Stop(appA) })
	if filepath.Dir(dirs["one/A"]) != filepath.Dir(dirs["one/B"]) || filepath.Dir(dirs["one/A"]) == filepath.Dir(dirs["two/A"]) {
		t.Fatalf("private directories: %v", dirs)
	}

	short, err := os.MkdirTemp("/tmp", "gwsbx-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	fits := New(short, fd.socket, &fakePuller{}, nil).(*provider)
	dir, err := fits.Start(appA, nil)
	t.Cleanup(func() { _ = fits.Stop(appA) })
	if err != nil || dir != filepath.Join(short, "sandbox", appA) {
		t.Fatalf("a short state directory's socket dir = %q, %v", dir, err)
	}
}

// A private directory that is not one (a link someone planted in a shared
// base, a directory of another mode) is not used as found: a link is passed
// over for the next base, a directory of this user's is closed to others.
// With no usable base the endpoint does not start and says why.
func TestShortPrivateDirectoryMustBeThisUsersOwn(t *testing.T) {
	planted, next := shortBase(t), shortBase(t)
	withBases(t, planted, next)
	fd := newFakeDocker(t)
	p := New(longState(t), fd.socket, &fakePuller{}, nil).(*provider)
	roots := p.shortRoots()
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, roots[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(roots[1], 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roots[1], 0o777); err != nil {
		t.Fatal(err)
	}
	dir, err := p.Start(appA, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop(appA) })
	if filepath.Dir(dir) != roots[1] {
		t.Fatalf("socket dir %s, want one in %s", dir, roots[1])
	}
	if info, err := os.Lstat(roots[1]); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("private directory mode %v, %v", info.Mode().Perm(), err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatalf("the link's target was written to: %v", entries)
	}

	withBases(t, planted)
	q := New(longState(t), fd.socket, &fakePuller{}, nil).(*provider)
	if err := os.Symlink(elsewhere, q.shortRoots()[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Start(appB, nil); err == nil || !strings.Contains(err.Error(), "no short private directory is usable") {
		t.Fatalf("Start without a usable directory = %v", err)
	}
	// Cleaning up never follows the link.
	if err := q.Stop(appB); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(q.shortRoots()[0]); err != nil {
		t.Fatalf("the planted link was removed: %v", err)
	}
}

// Reclaim removes the short directories of instances that are neither kept
// nor running here, and keeps the others.
func TestReclaimRemovesStaleShortDirectories(t *testing.T) {
	base := shortBase(t)
	withBases(t, base)
	fd := newFakeDocker(t)
	p := New(longState(t), fd.socket, &fakePuller{}, nil).(*provider)
	running, err := p.Start(appA, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop(appA) })
	root := filepath.Dir(running)
	kept := filepath.Join(root, shortName("app-keep00000000"))
	stale := filepath.Join(root, shortName("app-gone00000000"))
	for _, d := range []string{kept, stale} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Reclaim(t.Context(), map[string]bool{"app-keep00000000": true}); err != nil {
		t.Fatal(err)
	}
	for d, want := range map[string]bool{running: true, kept: true, stale: false} {
		if _, err := os.Lstat(d); (err == nil) != want {
			t.Fatalf("%s present=%t, want %t", d, err == nil, want)
		}
	}
}
