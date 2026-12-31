package docker

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

func TestComputeContainerCommands(t *testing.T) {
	log := filepath.Join(t.TempDir(), "args")
	installFakeDocker(t, "echo \"$*\" >> '"+log+"'\ncase \"$*\" in "+
		"*'{{.State.Running}}|{{.State.Pid}}'*) echo 'true|4321';; "+
		"'container inspect --format {{.Image}}'*) echo sha256:abc;; "+
		"*'{{len .RootFS.Layers}}'*) echo 101;; "+
		"'image inspect --format {{json .Config}} sha256:abc') echo '{\"Entrypoint\":[\"/entry\",\"a b\"],\"Cmd\":null}';; "+
		"stats*) echo '3.00%|1MiB / 2MiB';; esac")
	d, ctx := New(), context.Background()
	if err := d.StartContainer(ctx, "gwcc-a"); err != nil {
		t.Fatal(err)
	}
	if err := d.Commit(ctx, "gwcc-a", "img:1", false); err != nil {
		t.Fatal(err)
	}
	if pid, err := d.InitPID(ctx, "gwcc-a"); err != nil || pid != 4321 {
		t.Fatalf("pid = %d, %v", pid, err)
	}
	if n, err := d.ContainerImageLayers(ctx, "gwcc-a"); err != nil || n != 101 {
		t.Fatalf("layers = %d, %v", n, err)
	}
	if cpu, mem, err := d.ContainerStats(ctx, "gwcc-a"); err != nil || cpu != 3 || mem != 1<<20 {
		t.Fatalf("stats = %v %v %v", cpu, mem, err)
	}
	if got := d.NetworkCommand(); !slices.Equal(got, []string{"docker"}) {
		t.Fatalf("network command = %v", got)
	}
	args, _ := os.ReadFile(log)
	for _, want := range []string{"start gwcc-a", "commit --pause=false --change ENTRYPOINT [\"/entry\",\"a b\"] --change CMD [] gwcc-a img:1"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("argv lacks %q:\n%s", want, args)
		}
	}
}

func TestComputeContainerCommandFailures(t *testing.T) {
	installFakeDocker(t, "case \"$*\" in *'{{.State.Running}}'*) echo 'false|0';; *) echo 'Error: No such container' >&2; exit 1;; esac")
	d, ctx := New(), context.Background()
	if err := d.StartContainer(ctx, "gwcc-a"); err == nil || !strings.Contains(err.Error(), "No such container") {
		t.Fatalf("start = %v", err)
	}
	if err := d.Commit(ctx, "gwcc-a", "img:1", true); err == nil {
		t.Fatal("commit of a missing container succeeded")
	}
	if _, err := d.InitPID(ctx, "gwcc-a"); err == nil {
		t.Fatal("a stopped container has a pid")
	}
	if _, err := d.ContainerImageLayers(ctx, "gwcc-a"); err == nil {
		t.Fatal("layers of a missing container")
	}
}

func TestOnlyAWorkloadThatAsksKeepsItsInputOpen(t *testing.T) {
	for _, keep := range []bool{false, true} {
		if got := slices.Contains(buildRunArgs(runtime.WorkloadSpec{Name: "x", Image: "i", KeepStdin: keep}), "--interactive"); got != keep {
			t.Errorf("KeepStdin %v: --interactive %v", keep, got)
		}
	}
}
