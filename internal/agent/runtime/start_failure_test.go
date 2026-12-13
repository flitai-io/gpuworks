package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Output of failed `docker run`/`docker start` (docker 24–27 with
// nvidia-container-toolkit 1.14–1.17) and `nerdctl run` (1.7–2.0), as the CLI
// prints it to stderr. The driver/library mismatch is what docker printed on
// a node whose NVIDIA userspace libraries unattended-upgrades had moved from
// 580.95.05 to 580.196.07 under a loaded 580.95.05 kernel module.
const (
	stderrDriverMismatch = `docker: Error response from daemon: failed to create task for container: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: error during container init: error running hook #0: error running hook: exit status 1, stdout: , stderr: Auto-detected mode as 'legacy'
nvidia-container-cli: initialization error: nvml error: driver/library version mismatch: unknown

Run 'docker run --help' for more information
`
	stderrStartDriverMismatch = `Error response from daemon: failed to create task for container: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: error during container init: error running hook #0: error running hook: exit status 1, stdout: , stderr: Auto-detected mode as 'legacy'
nvidia-container-cli: initialization error: nvml error: driver/library version mismatch: unknown
Error: failed to start containers: gwws-ws-0123456789ab
`
	stderrNoGPUDriver = `docker: Error response from daemon: could not select device driver "" with capabilities: [[gpu]].

Run 'docker run --help' for more information
`
	stderrNoNVMLLibrary = `docker: Error response from daemon: failed to create task for container: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: error during container init: error running hook #0: error running hook: exit status 1, stdout: , stderr: Auto-detected mode as 'legacy'
nvidia-container-cli: initialization error: load library failed: libnvidia-ml.so.1: cannot open shared object file: no such file or directory: unknown.
`
	stderrNoNvidiaRuntime = `docker: Error response from daemon: unknown or invalid runtime name: nvidia.
See 'docker run --help'.
`
	stderrHookMissing = `docker: Error response from daemon: failed to create task for container: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: error during container init: error running hook #0: error running hook: exec: "nvidia-container-runtime-hook": executable file not found in $PATH: unknown.
`
	stderrCUDARequirement = `docker: Error response from daemon: failed to create task for container: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: error during container init: error running hook #0: error running hook: exit status 1, stdout: , stderr: Auto-detected mode as 'legacy'
nvidia-container-cli: requirement error: unsatisfied condition: cuda>=12.8, please update your driver to a newer version, or use an earlier cuda container: unknown.
`
	stderrPullDenied = `Unable to find image 'gpuworks/nope:1' locally
docker: Error response from daemon: pull access denied for gpuworks/nope, repository does not exist or may require 'docker login': denied: requested access to the resource is denied.
See 'docker run --help'.
`
	stderrManifestUnknown = `Unable to find image 'quay.io/jupyter/base-notebook:2099-01-01' locally
docker: Error response from daemon: manifest for quay.io/jupyter/base-notebook:2099-01-01 not found: manifest unknown: manifest unknown.
`
	stderrPortAllocated = `docker: Error response from daemon: failed to set up container networking: driver failed programming external connectivity on endpoint gwws-ws-0123456789ab (8d2f6f0b0e8e4bd0a6b1c1a7d0f3f2e1a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d4): Bind for 127.0.0.1:28300 failed: port is already allocated

Run 'docker run --help' for more information
`
	stderrNoSpace = `docker: Error response from daemon: mkdir /var/lib/docker/overlay2/4b1f0c1e9d2a7c3f-init: no space left on device.
See 'docker run --help'.
`
	stderrNerdctlPortInUse = `time="2026-12-13T08:12:01Z" level=fatal msg="failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: error during container init: error running prestart hook #0: exit status 1, stdout: , stderr: time=\"2026-12-13T08:12:01Z\" level=fatal msg=\"failed to call cni.Setup: plugin type=\\\"portmap\\\" failed (add): listen tcp4 127.0.0.1:28300: bind: address already in use\": unknown"
`
	stderrNerdctlPullDenied = `time="2026-12-13T08:12:01Z" level=fatal msg="failed to resolve reference \"docker.io/gpuworks/nope:1\": pull access denied, repository does not exist or may require authorization: server message: insufficient_scope: authorization failed"
`
	stderrNameConflict = `docker: Error response from daemon: Conflict. The container name "/gwws-ws-0123456789ab" is already in use by container "5f1c". You have to remove (or rename) that container to be able to reuse that name.
See 'docker run --help'.
`
)

func TestStartOutputFailureNamesTheCauseTheRuntimePrinted(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		want         error
	}{
		{"driver/library mismatch", stderrDriverMismatch, ErrGPUDriverMismatch},
		{"driver/library mismatch on start", stderrStartDriverMismatch, ErrGPUDriverMismatch},
		{"no GPU device driver", stderrNoGPUDriver, ErrGPURuntimeMissing},
		{"no NVML library", stderrNoNVMLLibrary, ErrGPURuntimeMissing},
		{"no nvidia runtime", stderrNoNvidiaRuntime, ErrGPURuntimeMissing},
		{"no toolkit hook", stderrHookMissing, ErrGPURuntimeMissing},
		// The image needs a newer driver: not a missing runtime.
		{"CUDA requirement", stderrCUDARequirement, nil},
		{"pull denied", stderrPullDenied, ErrRegistryRefused},
		{"manifest unknown", stderrManifestUnknown, ErrRegistryRefused},
		{"port allocated", stderrPortAllocated, ErrPortInUse},
		{"disk full", stderrNoSpace, ErrNoSpace},
		{"nerdctl port in use", stderrNerdctlPortInUse, ErrPortInUse},
		{"nerdctl pull denied", stderrNerdctlPullDenied, ErrRegistryRefused},
		{"name conflict", stderrNameConflict, nil},
		{"nothing", "", nil},
	} {
		if got := StartOutputFailure(tc.output); got != tc.want {
			t.Errorf("%s: StartOutputFailure = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRunDetachedMarksTheCauseAndDropsTheUsageHint(t *testing.T) {
	for _, tc := range []struct {
		stderr string
		want   error
	}{
		{stderrDriverMismatch, ErrGPUDriverMismatch},
		{stderrNoGPUDriver, ErrGPURuntimeMissing},
		{stderrPortAllocated, ErrPortInUse},
		{stderrNoSpace, ErrNoSpace},
		{stderrPullDenied, ErrRegistryRefused},
	} {
		stderr := filepath.Join(t.TempDir(), "stderr")
		if err := os.WriteFile(stderr, []byte(tc.stderr), 0o644); err != nil {
			t.Fatal(err)
		}
		cli := fakeRunCLI(t, "cat '"+stderr+"' >&2; exit 125")
		_, err := RunDetached(context.Background(), DetachedRun{CLI: cli, Name: "gwws-x"})
		if !errors.Is(err, tc.want) {
			t.Fatalf("%v: not marked %v", err, tc.want)
		}
		text := err.Error()
		if !strings.HasPrefix(text, cli+" run: exit status 125: ") || strings.Contains(text, "--help") || strings.Contains(text, "\n") {
			t.Fatalf("message %q: want the exit and the runtime's words on one line, without the usage hint", text)
		}
	}
	plain := fakeRunCLI(t, "printf '%s' '"+strings.TrimSpace(strings.Split(stderrNameConflict, "\n")[0])+"' >&2; exit 125")
	_, err := RunDetached(context.Background(), DetachedRun{CLI: plain, Name: "gwws-x"})
	for _, kind := range []error{ErrGPUDriverMismatch, ErrGPURuntimeMissing, ErrPortInUse, ErrNoSpace, ErrRegistryRefused} {
		if errors.Is(err, kind) {
			t.Fatalf("a name conflict is marked %v", kind)
		}
	}
	if err == nil || !strings.Contains(err.Error(), "is already in use by container") {
		t.Fatalf("err = %v", err)
	}
}

func TestCLIStartErrorKeepsTheExitErrorAndTheWords(t *testing.T) {
	exit := errors.New("exit status 1")
	err := CLIStartError("docker", "start", exit, stderrStartDriverMismatch)
	if !errors.Is(err, ErrGPUDriverMismatch) || !errors.Is(err, exit) {
		t.Fatalf("%v: classification or the exit error lost", err)
	}
	if !strings.HasPrefix(err.Error(), "docker start: exit status 1: Error response from daemon:") ||
		!strings.Contains(err.Error(), "driver/library version mismatch: unknown; Error: failed to start containers") {
		t.Fatalf("text = %q", err)
	}
	if got := CLIStartError("docker", "start", exit, ""); got == nil || got.Error() != "docker start: exit status 1" || !errors.Is(got, exit) {
		t.Fatalf("no output: %v", got)
	}
	if CLIStartError("docker", "start", nil, "anything") != nil {
		t.Fatal("success must stay nil")
	}
}
