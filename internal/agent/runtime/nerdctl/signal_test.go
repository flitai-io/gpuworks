package nerdctl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Signal is nerdctl kill --signal in the agent's namespace; a container
// already gone or stopped is no error, any other failure is.
func TestSignalSendsTheSignalAndToleratesAStoppedContainer(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	installFakeNerdctl(t, `printf '%s\n' "$*" >> '`+calls+`'`)
	if err := New().Signal(context.Background(), "gwjob-x", "TERM"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(calls)
	if !strings.HasSuffix(strings.TrimSpace(string(data)), "kill --signal TERM gwjob-x") {
		t.Fatalf("nerdctl was called with %q", data)
	}
	for _, answer := range []string{
		`echo 'FATA[0000] 1 errors: cannot kill container gwjob-x: is not running' >&2; exit 1`,
		`echo 'FATA[0000] 1 errors:\nno such container: gwjob-x' >&2; exit 1`,
	} {
		installFakeNerdctl(t, answer)
		if err := New().Signal(context.Background(), "gwjob-x", "KILL"); err != nil {
			t.Fatalf("%s: %v", answer, err)
		}
	}
	installFakeNerdctl(t, `echo 'FATA[0000] permission denied' >&2; exit 1`)
	if err := New().Signal(context.Background(), "gwjob-x", "KILL"); err == nil {
		t.Fatal("a refused kill read as success")
	}
}
