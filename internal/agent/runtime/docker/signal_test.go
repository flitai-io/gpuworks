package docker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Signal is docker kill --signal; a container already gone or stopped is no
// error, any other failure is, and a missing binary never reads as either.
func TestSignalSendsTheSignalAndToleratesAStoppedContainer(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	installFakeDocker(t, `printf '%s\n' "$*" >> '`+calls+`'`)
	if err := New().Signal(context.Background(), "gwjob-jobrun-0123456789ab", "TERM"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(calls)
	if strings.TrimSpace(string(data)) != "kill --signal TERM gwjob-jobrun-0123456789ab" {
		t.Fatalf("docker was called with %q", data)
	}
	for _, answer := range []string{
		`echo 'Error response from daemon: cannot kill container: gwjob-x: container gwjob-x is not running' >&2; exit 1`,
		`echo 'Error response from daemon: No such container: gwjob-x' >&2; exit 1`,
	} {
		installFakeDocker(t, answer)
		if err := New().Signal(context.Background(), "gwjob-x", "KILL"); err != nil {
			t.Fatalf("%s: %v", answer, err)
		}
	}
	installFakeDocker(t, `echo 'Error response from daemon: permission denied' >&2; exit 1`)
	if err := New().Signal(context.Background(), "gwjob-x", "KILL"); err == nil {
		t.Fatal("a refused kill read as success")
	}
	t.Setenv("PATH", t.TempDir())
	if err := New().Signal(context.Background(), "gwjob-x", "KILL"); err == nil {
		t.Fatal("a missing docker binary read as a stopped container")
	}
}
