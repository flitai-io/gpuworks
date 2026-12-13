package docker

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

// recordingDocker installs a fake docker that writes its argv (one line,
// space-joined) to a file and answers with answer; it returns the file.
func recordingDocker(t *testing.T, answer string) string {
	t.Helper()
	record := filepath.Join(t.TempDir(), "argv")
	installFakeDocker(t, "echo \"$*\" >> '"+record+"'\n"+answer)
	return record
}

func recorded(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestWorkspaceRunArgsPublishOnLoopbackOnly(t *testing.T) {
	args := buildRunArgs(runtime.WorkloadSpec{Name: "gwws-ws-0123456789ab", Image: "busybox",
		PortBindings: []runtime.PortBinding{{HostPort: 28301, Port: 22}, {HostPort: 28302, Port: 8888}},
		User:         "1000:1000", WorkingDir: "/work"})
	joined := strings.Join(args, " ")
	for _, want := range []string{"-p 127.0.0.1:28301:22", "-p 127.0.0.1:28302:8888", "--user 1000:1000", "--workdir /work"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q lack %q", joined, want)
		}
	}
	for _, a := range args {
		if strings.HasPrefix(a, "0.0.0.0") || a == "22" {
			t.Fatalf("a port is published beyond the loopback: %q", joined)
		}
	}
	host := workspaceRunArgs(runtime.WorkloadSpec{HostNetwork: true, PortBindings: []runtime.PortBinding{{HostPort: 1, Port: 2}}})
	if len(host) != 0 {
		t.Fatalf("host network renders bindings: %q", host)
	}
	if !New().PublishesPorts() || !runtime.RunsWorkspaces(New()) || !runtime.CommitsContainers(New()) {
		t.Fatal("docker must run workspaces and commit")
	}
}

func TestStartContainerAndCommitArgs(t *testing.T) {
	record := recordingDocker(t, "exit 0")
	d := New()
	if err := d.StartContainer(context.Background(), "gwws-a"); err != nil {
		t.Fatal(err)
	}
	if err := d.Commit(context.Background(), "gwws-a", "gpuworks.local/workspace-snapshot:ws-a-1", true); err != nil {
		t.Fatal(err)
	}
	if err := d.Commit(context.Background(), "gwws-a", "ref:b", false); err != nil {
		t.Fatal(err)
	}
	got := recorded(t, record)
	want := []string{"start gwws-a", "commit --pause=true gwws-a gpuworks.local/workspace-snapshot:ws-a-1", "commit --pause=false gwws-a ref:b"}
	if !slices.Equal(got, want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}
}

func TestStartAndCommitPropagateFailures(t *testing.T) {
	installFakeDocker(t, "echo 'Error response from daemon: No such container: gwws-a' >&2; exit 1")
	d := New()
	if err := d.StartContainer(context.Background(), "gwws-a"); err == nil {
		t.Fatal("start of a missing container succeeded")
	}
	if err := d.Commit(context.Background(), "gwws-a", "r:1", true); err == nil {
		t.Fatal("failed commit succeeded")
	}
}

// docker start of a stopped workspace on a node whose NVIDIA libraries were
// upgraded under a loaded older kernel module: the refusal keeps docker's
// words and is marked with the cause they name.
func TestStartContainerNamesTheCauseDockerPrinted(t *testing.T) {
	installFakeDocker(t, `cat >&2 <<'OUT'
Error response from daemon: failed to create task for container: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: error during container init: error running hook #0: error running hook: exit status 1, stdout: , stderr: Auto-detected mode as 'legacy'
nvidia-container-cli: initialization error: nvml error: driver/library version mismatch: unknown
Error: failed to start containers: gwws-a
OUT
exit 1`)
	err := New().StartContainer(context.Background(), "gwws-a")
	if !errors.Is(err, runtime.ErrGPUDriverMismatch) {
		t.Fatalf("%v: not marked as a driver/library mismatch", err)
	}
	if !strings.HasPrefix(err.Error(), "docker start: exit status 1: Error response from daemon:") || !strings.Contains(err.Error(), "version mismatch") {
		t.Fatalf("docker's words lost: %q", err)
	}
}

func TestWritableLayerSizeParsesAndRefusesGarbage(t *testing.T) {
	record := recordingDocker(t, "echo 'WARNING: something'; echo 1048576")
	n, err := New().WritableLayerSize(context.Background(), "gwws-a")
	if err != nil || n != 1048576 {
		t.Fatalf("size = %d, %v", n, err)
	}
	if got := recorded(t, record); got[0] != "container inspect --size --format {{.SizeRw}} gwws-a" {
		t.Fatalf("argv = %q", got)
	}
	installFakeDocker(t, "echo '<no value>'")
	if _, err := New().WritableLayerSize(context.Background(), "gwws-a"); err == nil {
		t.Fatal("garbage size accepted")
	}
}

func TestWritableLayerDirOnlyForOverlay2(t *testing.T) {
	installFakeDocker(t, "echo 'overlay2|/var/lib/docker/overlay2/abc/diff'")
	dir, err := New().WritableLayerDir(context.Background(), "gwws-a")
	if err != nil || dir != "/var/lib/docker/overlay2/abc/diff" {
		t.Fatalf("dir = %q, %v", dir, err)
	}
	for _, answer := range []string{"echo 'btrfs|'", "echo '|'", "echo 'overlayfs|'"} {
		installFakeDocker(t, answer)
		if _, err := New().WritableLayerDir(context.Background(), "gwws-a"); err == nil {
			t.Fatalf("%s gave a directory", answer)
		}
	}
}

func TestContainerStatsParsesDockerFormat(t *testing.T) {
	installFakeDocker(t, "echo '12.50%|1.5GiB / 31.2GiB'")
	cpu, mem, err := New().ContainerStats(context.Background(), "gwws-a")
	if err != nil || cpu != 12.5 || mem != 1.5*(1<<30) {
		t.Fatalf("stats = %v %d %v", cpu, mem, err)
	}
	installFakeDocker(t, "echo '--|-- / --'")
	if _, _, err := New().ContainerStats(context.Background(), "gwws-a"); err == nil {
		t.Fatal("a stopped container's placeholder parsed")
	}
}
