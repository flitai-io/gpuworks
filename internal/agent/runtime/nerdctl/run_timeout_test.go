package nerdctl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

func TestRunTimeoutIsNamedAndTheLateContainerIsRemoved(t *testing.T) {
	dir := t.TempDir()
	release := filepath.Join(dir, "release")
	removed := filepath.Join(dir, "removed")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	installFakeNerdctl(t, `case "$3" in
run) n=0; while [ ! -e '`+release+`' ] && [ "$n" -lt 150 ]; do n=$((n+1)); sleep 0.2; done; echo late-container-id;;
inspect) echo 'true|0';;
rm) printf '%s\n' "$*" >> '`+removed+`';;
esac`)
	runTimeout, abandonGrace = 100*time.Millisecond, time.Minute
	t.Cleanup(func() { runTimeout, abandonGrace = 0, 0 })

	d := New()
	_, err := d.Run(context.Background(), runtime.WorkloadSpec{Name: "gpuworks-abc", Image: "img"})
	if err == nil || !strings.Contains(err.Error(), "nerdctl run timed out after 100ms") {
		t.Fatalf("err=%v", err)
	}
	// What an inspection finds now is about to be removed: nobody may take it
	// for a container that stays.
	if st, err := d.Status(context.Background(), "gpuworks-abc"); err == nil {
		t.Fatalf("status while the run is unsettled = %+v", st)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, _ := os.ReadFile(removed)
		if strings.TrimSpace(string(data)) == "-n gpuworks rm -f late-container-id" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("late container was not removed; rm calls: %q", data)
		}
		time.Sleep(20 * time.Millisecond)
	}
	for d.runs.pending("gpuworks-abc") {
		if time.Now().After(deadline) {
			t.Fatal("the run never settled")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st, err := d.Status(context.Background(), "gpuworks-abc"); err != nil || !st.Exists {
		t.Fatalf("status after it = %+v %v", st, err)
	}
}
