package sandboxapi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// maxSocketPath is the longest path a unix socket can be bound at: the
// shorter sun_path (macOS 104 bytes, Linux 108) less its closing NUL. A
// longer one fails to bind with "invalid argument".
const maxSocketPath = 103

// socketDir is the directory instance id's socket goes in: its directory
// under the state directory when the socket path fits, else one in a short
// private directory of this agent's (shortRoots). Both are the same for
// the same instance every time, so an endpoint started anew (an agent
// restart) appears where the app container's bind already points.
func (p *provider) socketDir(id string) (string, error) {
	dir := filepath.Join(p.dir, id)
	if len(filepath.Join(dir, SocketName)) <= maxSocketPath {
		return dir, nil
	}
	var tried []error
	for _, root := range p.shortRoots() {
		dir := filepath.Join(root, shortName(id))
		if len(filepath.Join(dir, SocketName)) > maxSocketPath {
			continue
		}
		if err := ensurePrivate(root); err != nil {
			tried = append(tried, err)
			continue
		}
		return dir, nil
	}
	why := errors.Join(tried...)
	if why == nil {
		why = errors.New("every one's path is too long as well")
	}
	return "", fmt.Errorf("sandbox: the socket path under %s is longer than %d bytes and no short private directory is usable: %w",
		p.dir, maxSocketPath, why)
}

// shortRoots are the private directories a socket may go in when the state
// directory's path is too long, in order: in the user's runtime directory
// ($XDG_RUNTIME_DIR), in /run, in the temporary directory. Each is named
// after this agent's state directory, so two agents on one host never share
// one; none of them need exist.
func (p *provider) shortRoots() []string {
	sum := sha256.Sum256([]byte(p.agent))
	name := "gpuworks-sb-" + hex.EncodeToString(sum[:])[:12]
	var out []string
	seen := map[string]bool{}
	for _, base := range shortBases() {
		if base == "" || !filepath.IsAbs(base) || seen[base] {
			continue
		}
		seen[base] = true
		out = append(out, filepath.Join(base, name))
	}
	return out
}

// shortBases are the directories the short private directories go in.
var shortBases = func() []string { return []string{os.Getenv("XDG_RUNTIME_DIR"), "/run", os.TempDir()} }

// shortName is instance id's directory in a short private directory: a hash
// of the ID, as short whatever the ID's length.
func shortName(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])[:16]
}

// ensurePrivate creates dir (0700) or makes sure the one there is a
// directory of this user's that nobody else can enter: a base like /tmp is
// world-writable, and what is in it may have been put there by anyone.
func ensurePrivate(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return checkPrivate(dir)
}

// checkPrivate reports whether dir is a real directory (not a link) owned by
// this user; one that others can enter is closed to them again.
func checkPrivate(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%s belongs to another user (uid %d)", dir, st.Uid)
	}
	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// removeShortDirsLocked removes, from every short private directory of this
// agent that exists, the instance directories whose name match takes, then
// the private directory itself once it is empty. p.mu is held, so no Start
// is between making sure of a private directory and creating its instance
// directory.
func (p *provider) removeShortDirsLocked(match func(name string) bool) error {
	var errs []error
	for _, root := range p.shortRoots() {
		if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := checkPrivate(root); err != nil {
			continue // not this agent's to clean
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || len(e.Name()) != 16 || !match(e.Name()) {
				continue
			}
			if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
				errs = append(errs, err)
			}
		}
		// Fails while another instance's directory is in it.
		_ = os.Remove(root)
	}
	return errors.Join(errs...)
}
