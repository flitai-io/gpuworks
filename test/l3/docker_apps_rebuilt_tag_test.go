//go:build docker

package l3

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/proto"
)

// A tag rebuilt on the node in place (the edit, build, restart loop of an
// app's developer): a restart (a new generation) creates the container from
// the image the tag names now, not the one the running container was made
// from. The agent finds the tag present and does not pull it; the runtime
// resolves the tag when it creates the container.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppRestartUsesTheRebuiltTag -v
func TestDockerAppRestartUsesTheRebuiltTag(t *testing.T) {
	rig := newAppRig(t)
	id := newAppID(t)
	spec := rig.spec(t, id)
	name := apps.ContainerName(id)
	rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
	rig.waitStatus(id, 90*time.Second, "running", runningGen(1))
	first := containerImage(t, name)
	if first != imageID(t, rig.image) {
		t.Fatalf("container image %s, tag %s", first, imageID(t, rig.image))
	}

	// Rebuild the same tag: a new image under the old name.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM "+rig.image+"\nLABEL ai.gpuworks.l3.rebuilt="+id+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("docker", "build", "-q", "-t", rig.image, dir).CombinedOutput(); err != nil {
		t.Fatalf("rebuild: %v: %s", err, out)
	}
	rebuilt := imageID(t, rig.image)
	if rebuilt == first {
		t.Fatal("the rebuild did not change the image")
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", "-f", first).Run() })

	// The running container keeps its image until it is replaced.
	if got := containerImage(t, name); got != first {
		t.Fatalf("the running container changed image: %s", got)
	}
	spec.Generation = 2
	rig.m.ApplyUpdate([]proto.AppDesiredState{spec}, nil)
	rig.waitStatus(id, 90*time.Second, "running generation 2", runningGen(2))
	if got := containerImage(t, name); got != rebuilt {
		t.Fatalf("restarted container image = %s, want the rebuilt %s (old %s)", got, rebuilt, first)
	}
	rig.m.ApplyUpdate(nil, []string{id})
	rig.waitStatus(id, 60*time.Second, "removed", func(st proto.AppStatus) bool { return st.State == proto.AppStopped && st.Generation == 0 })
}

func containerImage(t *testing.T, name string) string {
	t.Helper()
	out, err := exec.Command("docker", "inspect", "-f", "{{.Image}}", name).Output()
	if err != nil {
		t.Fatalf("inspect %s: %v", name, err)
	}
	return strings.TrimSpace(string(out))
}
