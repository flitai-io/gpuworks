//go:build docker

package l3

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/agent/sandboxapi"
	"gpuworks.ai/gpuworks/internal/proto"
)

// An agent whose state directory is too long for a unix socket path still
// gives its app a sandbox: the socket is bound in a short private directory
// of the agent's, that directory is what the app container binds, the app
// reaches the daemon through it, and stopping the instance removes it.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppSandboxWithALongStateDirectory -v
func TestDockerAppSandboxWithALongStateDirectory(t *testing.T) {
	requireDocker(t)
	ensureJobImage(t)
	socket, ok := dockerdrv.LocalSocket()
	if !ok {
		skipDocker(t, errNoLocalSocket)
	}
	var state string
	rig := newAppRig(t, func(c *apps.Config) {
		state = filepath.Join(c.StateDir, strings.Repeat("s", 100))
		if err := os.MkdirAll(state, 0o700); err != nil {
			t.Fatal(err)
		}
		c.StateDir = state
		c.Sandbox = sandboxapi.New(state, socket, nil, slog.Default())
	})
	id := newAppID(t)
	spec := rig.spec(t, id)
	spec.Sandbox = true
	name := apps.ContainerName(id)
	t.Cleanup(func() { removeLabelled(proto.SandboxLabel + "=" + id) })

	rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
	running := rig.waitStatus(id, 90*time.Second, "running", runningGen(1))
	if running.Sandbox == nil || !running.Sandbox.Available {
		t.Fatalf("sandbox status of the running instance = %+v", running.Sandbox)
	}
	var source string
	for _, m := range inspectContainer(t, name).Mounts {
		if m.Destination == proto.SandboxSocketDir {
			source = m.Source
		}
	}
	if source == "" || strings.HasPrefix(source, state) || len(filepath.Join(source, sandboxapi.SocketName)) > 103 {
		t.Fatalf("the container binds %q for its sandbox (state %d bytes)", source, len(state))
	}
	if info, err := os.Stat(filepath.Dir(source)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("private directory %s: %v %v", filepath.Dir(source), info, err)
	}
	if out := appCall(t, spec.WebPort, "/docker/ping"); out.Status != http.StatusOK || out.Body != "OK" {
		t.Fatalf("_ping through the short socket = %+v", out)
	}

	spec.Running = false
	mark := rig.mark()
	rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
	rig.waitAfter(mark, id, 60*time.Second, "stopped", isState(proto.AppStopped))
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("the short socket directory after the stop: %v", err)
	}
}
