package nerdctl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

func TestNerdctlWorkspaceRunArgsAndCapabilities(t *testing.T) {
	args := New().buildRunArgs(runtime.WorkloadSpec{Name: "gwws-a", Image: "busybox",
		PortBindings: []runtime.PortBinding{{HostPort: 28301, Port: 22}}, User: "1000", WorkingDir: "/w"})
	joined := strings.Join(args, " ")
	for _, want := range []string{"-p 127.0.0.1:28301:22", "--user 1000", "--workdir /w"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q lack %q", joined, want)
		}
	}
	d := New()
	if !runtime.RunsWorkspaces(d) || !runtime.CommitsContainers(d) {
		t.Fatal("nerdctl must run workspaces and commit")
	}
	if _, ok := any(d).(runtime.WritableLayerDirer); ok {
		t.Fatal("nerdctl must not claim a writable layer directory")
	}
}

func TestNerdctlStartCommitSizeStatsArgs(t *testing.T) {
	record := filepath.Join(t.TempDir(), "argv")
	installFakeNerdctl(t, "echo \"$*\" >> '"+record+"'\ncase \"$3 $4\" in 'container inspect') echo 4096;; 'stats --no-stream') echo '3.00%|12MiB / 1GiB';; esac")
	d := New()
	ctx := context.Background()
	if err := d.StartContainer(ctx, "gwws-a"); err != nil {
		t.Fatal(err)
	}
	if err := d.Commit(ctx, "gwws-a", "r:1", true); err != nil {
		t.Fatal(err)
	}
	if n, err := d.WritableLayerSize(ctx, "gwws-a"); err != nil || n != 4096 {
		t.Fatalf("size %d %v", n, err)
	}
	if cpu, mem, err := d.ContainerStats(ctx, "gwws-a"); err != nil || cpu != 3 || mem != 12<<20 {
		t.Fatalf("stats %v %d %v", cpu, mem, err)
	}
	data, _ := os.ReadFile(record)
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		"-n gpuworks start gwws-a",
		"-n gpuworks commit --pause=true gwws-a r:1",
		"-n gpuworks container inspect --size --format {{.SizeRw}} gwws-a",
		"-n gpuworks stats --no-stream --format {{.CPUPerc}}|{{.MemUsage}} gwws-a",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("argv = %q\nwant %q", got, want)
	}
}

func TestNerdctlWorkspaceFailuresPropagate(t *testing.T) {
	installFakeNerdctl(t, "echo 'FATA[0000] no such container' >&2; exit 1")
	d := New()
	if err := d.StartContainer(context.Background(), "gwws-a"); err == nil {
		t.Fatal("start succeeded")
	}
	if err := d.Commit(context.Background(), "gwws-a", "r:1", false); err == nil {
		t.Fatal("commit succeeded")
	}
	if _, err := d.WritableLayerSize(context.Background(), "gwws-a"); err == nil {
		t.Fatal("size succeeded")
	}
}

// nerdctl start of a workspace whose published port another process took
// meanwhile: the refusal keeps nerdctl's words and is marked with the cause.
func TestNerdctlStartContainerNamesTheCause(t *testing.T) {
	installFakeNerdctl(t, `cat >&2 <<'OUT'
time="2026-12-13T08:12:01Z" level=fatal msg="failed to call cni.Setup: plugin type=\"portmap\" failed (add): listen tcp4 127.0.0.1:28300: bind: address already in use"
OUT
exit 1`)
	err := New().StartContainer(context.Background(), "gwws-a")
	if !errors.Is(err, runtime.ErrPortInUse) {
		t.Fatalf("%v: not marked as a port in use", err)
	}
	if !strings.HasPrefix(err.Error(), "nerdctl start: exit status 1: ") || !strings.Contains(err.Error(), "bind: address already in use") {
		t.Fatalf("nerdctl's words lost: %q", err)
	}
}
