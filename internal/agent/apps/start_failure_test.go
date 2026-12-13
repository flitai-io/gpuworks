package apps

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// The refusals a runtime driver returns for a container it would not create
// or start, built as the docker driver builds them (runtime.CLIStartError on
// docker's stderr). The driver/library mismatch is docker's output on a node
// whose NVIDIA userspace libraries unattended-upgrades moved from 580.95.05 to
// 580.196.07 under a loaded 580.95.05 kernel module.
const dockerDriverMismatch = `docker: Error response from daemon: failed to create task for container: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: error during container init: error running hook #0: error running hook: exit status 1, stdout: , stderr: Auto-detected mode as 'legacy'
nvidia-container-cli: initialization error: nvml error: driver/library version mismatch: unknown

Run 'docker run --help' for more information
`

func dockerRefusal(verb, stderr string) error {
	return runtime.CLIStartError("docker", verb, errors.New("exit status 125"), stderr)
}

func TestStartFailureNamesTheCauseTheDriverMarked(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"driver mismatch", dockerRefusal("run", dockerDriverMismatch), proto.ErrorAppGPUDriverMismatch},
		{"no gpu driver", dockerRefusal("run", `docker: Error response from daemon: could not select device driver "" with capabilities: [[gpu]].`), proto.ErrorAppGPURuntimeMissing},
		{"port", dockerRefusal("run", "docker: Error response from daemon: driver failed programming external connectivity on endpoint gwws-a (8d2f): Bind for 127.0.0.1:28300 failed: port is already allocated"), proto.ErrorAppPortInUse},
		{"disk", dockerRefusal("run", "docker: Error response from daemon: mkdir /var/lib/docker/overlay2/4b1f-init: no space left on device."), proto.ErrorAppDiskFull},
		{"image", dockerRefusal("run", "docker: Error response from daemon: pull access denied for gpuworks/nope, repository does not exist or may require 'docker login': denied: requested access to the resource is denied."), proto.ErrorAppImagePull},
		{"agent disk", fmt.Errorf("write marker: %w", &os.PathError{Op: "write", Path: "/var/lib/gpuworks/apps/m", Err: syscall.ENOSPC}), proto.ErrorAppDiskFull},
		// Not the runtime's mark: the apps layer never reads the text.
		{"unmarked text", errors.New("docker: Error response from daemon: port is already allocated"), proto.ErrorWorkspaceStart},
		{"other refusal", dockerRefusal("run", `docker: Error response from daemon: Conflict. The container name "/gwws-a" is already in use by container "5f1c".`), proto.ErrorWorkspaceStart},
	} {
		code, message := startFailure(tc.err, proto.ErrorWorkspaceStart)
		if code != tc.want {
			t.Errorf("%s: code = %s, want %s", tc.name, code, tc.want)
		}
		if message != tc.err.Error() {
			t.Errorf("%s: message = %q, want the error's text", tc.name, message)
		}
	}
}

func TestBoundFailureMessageKeepsBothEnds(t *testing.T) {
	short := "docker run: exit status 125: bad"
	if boundFailureMessage(short) != short {
		t.Fatal("a short message changed")
	}
	long := "docker run: exit status 125: " + strings.Repeat("é", 400) + " nvml error: driver/library version mismatch: unknown"
	got := boundFailureMessage(long)
	if len(got) > failureMessageMax || !strings.HasPrefix(got, "docker run: exit status 125: ") ||
		!strings.HasSuffix(got, "driver/library version mismatch: unknown") || !strings.Contains(got, " … ") {
		t.Fatalf("bounded = %q (%d bytes)", got, len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatalf("cut inside a rune: %q", got)
	}
}

// A workspace whose container docker refuses: created, and started again
// after a stop, each fails with the cause and docker's words.
func TestWorkspaceStartFailsWithTheRuntimeCause(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		w := newWSHarness(t)
		w.ws.with(func(d *wsDriver) { d.runErr = dockerRefusal("run", dockerDriverMismatch) })
		w.apply(w.spec())
		st := w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorAppGPUDriverMismatch)
		if !strings.Contains(st.Message, "driver/library version mismatch") || strings.Contains(st.Message, "--help") {
			t.Fatalf("message = %q", st.Message)
		}
	})
	t.Run("start", func(t *testing.T) {
		w := newWSHarness(t)
		spec := w.spec()
		w.apply(spec)
		w.rec.waitState(t, proto.WorkspaceRunning, "")
		spec.Desired = proto.WorkspaceDesiredStopped
		w.apply(spec)
		w.rec.waitState(t, proto.WorkspaceStopped, "")
		w.ws.with(func(d *wsDriver) {
			d.startErr = runtime.CLIStartError("docker", "start", errors.New("exit status 1"),
				"Error response from daemon: driver failed programming external connectivity on endpoint gwws-a (8d2f): Bind for 127.0.0.1:28300 failed: port is already allocated\nError: failed to start containers: gwws-a")
		})
		spec.Desired = proto.WorkspaceDesiredRunning
		w.apply(spec)
		st := w.rec.waitState(t, proto.WorkspaceFailed, proto.ErrorAppPortInUse)
		if !strings.Contains(st.Message, "port is already allocated") {
			t.Fatalf("message = %q", st.Message)
		}
	})
}

func TestJobRunStartFailsWithTheRuntimeCause(t *testing.T) {
	j := newJobHarness(t)
	j.driver.set(func(d *fakeDriver) { d.runErr = dockerRefusal("run", dockerDriverMismatch) })
	failed := j.jobs.waitAfter(t, j, proto.AppJobFailed)
	if failed.Code != proto.ErrorAppGPUDriverMismatch || !strings.Contains(failed.Message, "driver/library version mismatch") {
		t.Fatalf("failed = %+v", failed)
	}
}

func TestAppInstanceStartFailsWithTheRuntimeCause(t *testing.T) {
	h := newHarness(t)
	h.driver.runErr = dockerRefusal("run", `docker: Error response from daemon: could not select device driver "" with capabilities: [[gpu]].`)
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppGPURuntimeMissing)
	if !strings.Contains(failed.Message, "could not select device driver") {
		t.Fatalf("message = %q", failed.Message)
	}
}
