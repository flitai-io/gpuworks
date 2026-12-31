//go:build linux

package sshd

import (
	"bytes"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// scpClient is the OpenSSH client, made to speak the protocol of the releases
// before 9, to an image that has no scp.
func scpClient(t *testing.T) (run func(args ...string) (string, error), remote string) {
	t.Helper()
	program, err := exec.LookPath("scp")
	if err != nil {
		t.Skip("this machine has no scp")
	}
	transport, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("this machine has no ssh")
	}
	s := newServer(t)
	key := filepath.Join(t.TempDir(), "key")
	block, err := ssh.MarshalPrivateKey(s.private, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(s.address)
	options := []string{"-S", transport, "-F", "/dev/null", "-P", port, "-i", key, "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR", "-q"}
	if out, _ := exec.Command(program, "-O").CombinedOutput(); !strings.Contains(string(out), "unknown option") && !strings.Contains(string(out), "illegal option") {
		options = append(options, "-O")
	}
	t.Setenv("PATH", t.TempDir()) // the image's
	return func(args ...string) (string, error) {
		out, err := exec.Command(program, append(options, args...)...).CombinedOutput()
		return string(out), err
	}, own(passwdFile, os.Geteuid()).name + "@" + host + ":"
}

func TestFilesOverAnOldSCP(t *testing.T) {
	run, remote := scpClient(t)
	here, there, back := t.TempDir(), t.TempDir(), t.TempDir()
	content := bytes.Repeat([]byte("0123456789abcdef"), 1<<17)
	old := time.Unix(1_500_000_000, 0)
	write := func(name string, content []byte, mode os.FileMode) {
		t.Helper()
		name = filepath.Join(here, name)
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, content, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(name, old, old); err != nil {
			t.Fatal(err)
		}
	}
	write("tree/model.bin", content, 0o640)
	write("tree/sub/a name with spaces", []byte("x"), 0o755)
	write("tree/empty", nil, 0o600)
	if out, err := run("-r", "-p", filepath.Join(here, "tree"), remote+there); err != nil {
		t.Fatalf("to the container: %v %s", err, out)
	}
	if out, err := run("-r", "-p", remote+filepath.Join(there, "tree"), back); err != nil {
		t.Fatalf("from the container: %v %s", err, out)
	}
	for name, want := range map[string]struct {
		content []byte
		mode    os.FileMode
	}{"tree/model.bin": {content, 0o640}, "tree/sub/a name with spaces": {[]byte("x"), 0o755}, "tree/empty": {nil, 0o600}} {
		for _, dir := range []string{there, back} {
			got, err := os.ReadFile(filepath.Join(dir, name))
			info, serr := os.Stat(filepath.Join(dir, name))
			if err != nil || serr != nil || !bytes.Equal(got, want.content) || info.Mode() != want.mode || !info.ModTime().Equal(old) {
				t.Errorf("%s in %s: %d bytes, %v, %v, %v", name, dir, len(got), err, serr, info)
			}
		}
	}

	// Onto a file that is there and longer, and two into a directory.
	target := filepath.Join(there, "tree/model.bin")
	if out, err := run(filepath.Join(here, "tree/sub/a name with spaces"), remote+target); err != nil {
		t.Fatalf("over a file: %v %s", err, out)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "x" {
		t.Errorf("over a longer file: %d bytes, %v", len(got), err)
	}
	if out, err := run(filepath.Join(here, "tree/empty"), filepath.Join(here, "tree/model.bin"), remote+there); err != nil {
		t.Fatalf("two files: %v %s", err, out)
	}
	if got, err := os.ReadFile(filepath.Join(there, "model.bin")); err != nil || !bytes.Equal(got, content) {
		t.Errorf("the second of two: %d bytes, %v", len(got), err)
	}
}

func TestAnOldSCPIsToldWhatFailed(t *testing.T) {
	run, remote := scpClient(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"no such file or directory": {remote + filepath.Join(dir, "missing"), t.TempDir()},
		"without -r":                {remote + dir, t.TempDir()},
		"not a directory":           {file, file, remote + file},
		"No such file":              {file, remote + filepath.Join(dir, "missing", "file")},
	} {
		if out, err := run(args...); err == nil || !strings.Contains(strings.ToLower(out), strings.ToLower(name)) {
			t.Errorf("%s: %v %q", name, err, out)
		}
	}
	// The files after one that fails are copied.
	if out, err := run(remote+filepath.Join(dir, "missing"), remote+file, t.TempDir()); err == nil {
		t.Errorf("a missing file among two: %q", out)
	}
}

func TestSCPKeepsToItsDirectory(t *testing.T) {
	dir := t.TempDir()
	inside := filepath.Join(dir, "in")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, sent := range []string{"C0644 1 ../out\nx\x00", "D0755 0 ..\nC0644 1 out\nx\x00E\n", "C0644 1 .\nx\x00", "C0644 -1 out\n", "C0644 1\n", "E\n", "\n", "X\n",
		"C0644 9 " + strings.Repeat("n", scpLine) + "\n"} {
		var out bytes.Buffer
		if err := serveSCP([]string{"-r", "-t", inside}, strings.NewReader(sent), &out); err == nil || !bytes.Contains(out.Bytes(), []byte("\x02scp: ")) && len(sent) < scpLine {
			t.Errorf("%.20q: %v, answered %q", sent, err, out.String())
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 1 {
			t.Fatalf("%.20q: %v", sent, entries)
		}
	}
	// A connection that ends in the middle of a file is no copy.
	if err := serveSCP([]string{"-t", inside}, strings.NewReader("C0644 5 cut\nab"), &bytes.Buffer{}); err == nil {
		t.Error("half a file is taken for a whole one")
	}
	if err := serveSCP([]string{"-f", "-t", inside}, strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Error("both sides at once")
	}
}
