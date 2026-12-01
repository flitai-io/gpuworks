//go:build docker

package l3

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/agent/sandboxapi"
	"gpuworks.ai/gpuworks/internal/proto"
)

// An app that asks for a sandbox gets DOCKER_HOST and the endpoint's
// directory bound into its real container, and what it does through the
// endpoint reaches the real daemon restricted: a privileged create is refused,
// a container it creates carries the instance's limits and label, it sees its
// sandbox containers and not its own container, a second one beyond the limit
// is refused, the instance's status counts them, and stopping the instance
// removes them and the endpoint's socket.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppSandboxFromTheAppContainer -v
func TestDockerAppSandboxFromTheAppContainer(t *testing.T) {
	requireDocker(t)
	ensureJobImage(t)
	socket, ok := dockerdrv.LocalSocket()
	if !ok {
		skipDocker(t, errNoLocalSocket)
	}
	rig := newAppRig(t, func(c *apps.Config) {
		c.Sandbox = sandboxapi.New(c.StateDir, socket, nil, slog.Default())
	})
	id := newAppID(t)
	spec := rig.spec(t, id)
	spec.Sandbox = true
	spec.SandboxLimits = &proto.SandboxLimits{MemoryBytes: 128 << 20, NanoCPUs: 5e8, PidsLimit: 64, MaxContainers: 1}
	name := apps.ContainerName(id)
	t.Cleanup(func() { removeLabelled(proto.SandboxLabel + "=" + id) })

	rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
	running := rig.waitStatus(id, 90*time.Second, "running", runningGen(1))
	if running.Sandbox == nil || !running.Sandbox.Available {
		t.Fatalf("sandbox status of the running instance = %+v", running.Sandbox)
	}
	info := inspectContainer(t, name)
	if got := info.env("DOCKER_HOST"); got != apps.SandboxDockerHost {
		t.Fatalf("DOCKER_HOST = %q", got)
	}
	bound := false
	for _, m := range info.Mounts {
		if m.Destination == proto.SandboxSocketDir && m.RW {
			bound = true
		}
	}
	if !bound {
		t.Fatalf("the sandbox directory is not bound into the container: %+v", info.Mounts)
	}
	if _, err := os.Stat(filepath.Join(rig.state, "sandbox", id, sandboxapi.SocketName)); err != nil {
		t.Fatalf("the endpoint's socket: %v", err)
	}
	if info.Config.Labels[proto.SandboxLabel] != "" {
		t.Fatalf("the app's own container carries the sandbox label: %v", info.Config.Labels)
	}

	var sandboxID string
	t.Run("ping_and_refused_privileged_create", func(t *testing.T) {
		if out := appCall(t, spec.WebPort, "/docker/ping"); out.Status != http.StatusOK || out.Body != "OK" {
			t.Fatalf("_ping = %+v", out)
		}
		if out := appCall(t, spec.WebPort, "/docker/privileged?image="+q(jobImage)); out.Status != http.StatusForbidden {
			t.Fatalf("privileged create = %+v", out)
		}
		if ids := labelled(proto.SandboxLabel + "=" + id); len(ids) != 0 {
			t.Fatalf("a refused create reached the daemon: %v", ids)
		}
	})

	t.Run("a_created_container_carries_the_limits_and_label", func(t *testing.T) {
		run := appCall(t, spec.WebPort, "/docker/run?image="+q(jobImage))
		if run.Status != http.StatusNoContent || run.ID == "" {
			t.Fatalf("sandbox run = %+v", run)
		}
		sandboxID = run.ID
		sandbox := inspectContainer(t, run.ID)
		if !sandbox.State.Running || sandbox.Config.Labels[proto.SandboxLabel] != id ||
			sandbox.HostConfig.Memory != 128<<20 || sandbox.HostConfig.NanoCpus != 5e8 || sandbox.HostConfig.PidsLimit != 64 || sandbox.HostConfig.Privileged {
			t.Fatalf("sandbox container = %+v", sandbox)
		}
		// One container is the instance's limit: a second is refused.
		if again := appCall(t, spec.WebPort, "/docker/run?image="+q(jobImage)); again.Status != http.StatusConflict {
			t.Fatalf("a create beyond the limit = %+v, want %d", again, http.StatusConflict)
		}
		if ids := labelled(proto.SandboxLabel + "=" + id); len(ids) != 1 {
			t.Fatalf("sandbox containers = %v, want one", ids)
		}
	})
	if t.Failed() {
		return
	}

	t.Run("the_app_sees_its_sandbox_containers_and_not_its_own_container", func(t *testing.T) {
		var listed []struct{ Id string }
		out := appCall(t, spec.WebPort, "/docker/get?path="+q("/containers/json?all=1"))
		if out.Status != http.StatusOK || json.Unmarshal([]byte(out.Body), &listed) != nil || len(listed) != 1 || listed[0].Id != sandboxID {
			t.Fatalf("listing through the endpoint = %+v (want only %s)", out, sandboxID)
		}
		own := "/containers/" + name
		if out := appCall(t, spec.WebPort, "/docker/get?path="+q(own+"/json")); out.Status != http.StatusNotFound {
			t.Fatalf("inspect of the app's own container through the endpoint = %+v", out)
		}
		if out := appCall(t, spec.WebPort, "/docker/delete?path="+q(own+"?force=1")); out.Status != http.StatusNotFound {
			t.Fatalf("removal of the app's own container through the endpoint = %+v", out)
		}
		if !inspectContainer(t, name).State.Running {
			t.Fatal("the app container is not running after the refused removal")
		}
	})

	t.Run("status_counts_the_sandbox_containers", func(t *testing.T) {
		// The count is read from the daemon in the background, at most every
		// 15 seconds; the periodic check reports the change.
		rig.waitStatus(id, 60*time.Second, "a status counting the one sandbox container", func(st proto.AppStatus) bool {
			return st.State == proto.AppRunning && st.Sandbox != nil && st.Sandbox.Available && st.Sandbox.Containers == 1
		})
	})

	t.Run("stop_removes_the_sandbox_containers_and_the_socket", func(t *testing.T) {
		spec.Running = false
		mark := rig.mark()
		rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
		rig.waitAfter(mark, id, 60*time.Second, "stopped", isState(proto.AppStopped))
		if ids := labelled(proto.SandboxLabel + "=" + id); len(ids) != 0 {
			t.Fatalf("sandbox containers left after the stop: %v", ids)
		}
		if _, err := os.Stat(filepath.Join(rig.state, "sandbox", id, sandboxapi.SocketName)); !os.IsNotExist(err) {
			t.Fatalf("the endpoint's socket after the stop: %v", err)
		}
		if containerExists(name) {
			t.Fatal("the stopped instance's container is still there")
		}
	})
}
