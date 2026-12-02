package apps

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestStartPullsMountsRunsAndReportsRunning(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.Network = func() proto.NetworkConfig {
			return proto.NetworkConfig{HTTPProxy: "http://proxy:3128", HTTPSProxy: "http://proxy:3128", NoProxy: "10.0.0.0/8"}
		}
	})
	spec := h.spec()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	running := h.rec.waitState(t, proto.AppRunning, "")
	if running.Generation != 1 || running.ID != testID {
		t.Fatalf("running status = %+v", running)
	}
	h.rec.waitFor(t, "pulling", func(st proto.AppStatus) bool { return st.State == proto.AppPulling })

	ws := h.driver.lastRun()
	if ws.Name != "gwapp-"+testID || !ws.HostNetwork || len(ws.GPUIndexes) != 0 || ws.Image != spec.Image {
		t.Fatalf("workload = %+v", ws)
	}
	// Compose semantics: the command replaces the image's CMD and keeps its
	// ENTRYPOINT; this spec sets no entrypoint.
	if len(ws.Entrypoint) != 0 || !slices.Equal(ws.Cmd, spec.Command) {
		t.Fatalf("entrypoint/cmd = %v / %v, want the image's entrypoint and the app's command as CMD", ws.Entrypoint, ws.Cmd)
	}
	if ws.Env["EVALSCOPE_DEFAULT_API_KEY"] != "gw-secret" || ws.Env["HTTP_PROXY"] != "http://proxy:3128" || ws.Env["https_proxy"] != "http://proxy:3128" {
		t.Fatalf("env = %v", ws.Env)
	}
	if ws.Env["NO_PROXY"] != "10.0.0.0/8,127.0.0.1,localhost,::1" || ws.Env["no_proxy"] != ws.Env["NO_PROXY"] {
		t.Fatalf("NO_PROXY = %q / %q", ws.Env["NO_PROXY"], ws.Env["no_proxy"])
	}
	if _, ok := ws.Env["DOCKER_HOST"]; ok {
		t.Fatal("DOCKER_HOST set for an app without a sandbox")
	}
	labels := h.driver.containers[ws.Name].labels
	if labels[LabelInstance] != testID || labels[LabelGeneration] != "1" || labels[LabelApp] != "evalscope" {
		t.Fatalf("labels = %v", labels)
	}
	// The sandbox endpoint owns every container labelled with the instance
	// under proto.SandboxLabel; the app's own container must not be one.
	if _, ok := labels[proto.SandboxLabel]; ok {
		t.Fatalf("app container carries the sandbox label: %v", labels)
	}
	wantMounts := []runtime.Mount{
		{Source: h.dataDir(".gpuworks/apps/evalscope"), Target: "/data/app"},
		{Source: h.dataDir(".gpuworks/apps/evalscope/" + testID), Target: "/data/instance"},
	}
	if !slices.Equal(ws.Mounts, wantMounts) {
		t.Fatalf("mounts = %+v, want %+v", ws.Mounts, wantMounts)
	}
	info, err := os.Stat(wantMounts[1].Source)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o775 {
		t.Fatalf("instance data dir = %v, %v", info, err)
	}
	// The gateway endpoint listens on the node's loopback.
	conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(spec.GatewayPort))
	if err != nil {
		t.Fatalf("gateway endpoint not listening: %v", err)
	}
	_ = conn.Close()
}

func TestImagePullFailureIsReportedAndRetried(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	h.driver.pullErr[spec.Image] = errors.New("manifest unknown")
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppImagePull)
	if failed.Message == "" {
		t.Fatal("failure without a message")
	}
	eventually(t, "a second pull after the backoff", func() bool {
		h.driver.mu.Lock()
		defer h.driver.mu.Unlock()
		return len(h.driver.pulls) >= 2
	})
	if h.driver.runCount() != 0 {
		t.Fatal("a container was created without its image")
	}
	// The image becomes reachable: the next try succeeds.
	h.driver.set(func(d *fakeDriver) { delete(d.pullErr, spec.Image) })
	h.rec.waitState(t, proto.AppRunning, "")
}

// The candidates the server planned are pulled in order, and a mirror's image
// is tagged with the canonical name it is launched from.
func TestPullCandidatesAreUsedAndTagged(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	mirror := "swr.cn-north-4.myhuaweicloud.com/gpuworks/evalscope:1.14.0-r6"
	spec.ImagePullCandidates = []proto.ImagePullCandidate{{Ref: spec.Image}, {Ref: mirror}}
	h.driver.pullErr[spec.Image] = errors.New("TLS handshake timeout")
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	if got := h.driver.lastRun().Image; got != spec.Image {
		t.Fatalf("launched from %q, want the canonical name", got)
	}
}

func TestMountResolvingOutsideTheStorageIsRefused(t *testing.T) {
	h := newHarness(t)
	outside := t.TempDir()
	mustMkdir(t, h.dataDir(".gpuworks/apps"))
	if err := os.Symlink(outside, h.dataDir(".gpuworks/apps/evalscope")); err != nil {
		t.Fatal(err)
	}
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppMount)
	if failed.Message == "" {
		t.Fatal("mount failure without a message")
	}
	if h.driver.runCount() != 0 {
		t.Fatal("a container was created with a mount outside its storage")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("created %v outside the storage", entries)
	}
}

func TestMountFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		mount proto.AppMount
	}{
		"unknown storage": {mount: proto.AppMount{StorageID: 9, Rel: ".gpuworks/apps/evalscope", Target: "/data/app"}},
		"storage root":    {mount: proto.AppMount{StorageID: 2, Rel: "", Target: "/data/app"}},
		"escaping rel":    {mount: proto.AppMount{StorageID: 2, Rel: "../etc", Target: "/data/app"}},
		"relative target": {mount: proto.AppMount{StorageID: 2, Rel: ".gpuworks/apps/evalscope", Target: "data"}},
		// The platform binds nothing of a storage outside the app's own
		// data directory, read-only or not.
		"other app's data":    {mount: proto.AppMount{StorageID: 2, Rel: ".gpuworks/apps/other", Target: "/data/app", ReadOnly: true}},
		"prefix lookalike":    {mount: proto.AppMount{StorageID: 2, Rel: ".gpuworks/apps/evalscope-2", Target: "/data/app"}},
		"user files":          {mount: proto.AppMount{StorageID: 2, Rel: "files/x", Target: "/data/app", ReadOnly: true}},
		"platform directory":  {mount: proto.AppMount{StorageID: 2, Rel: ".gpuworks/apps", Target: "/data/app", ReadOnly: true}},
		"climbing out of app": {mount: proto.AppMount{StorageID: 2, Rel: ".gpuworks/apps/evalscope/../other", Target: "/data/app"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			spec := h.spec()
			spec.Mounts = []proto.AppMount{tc.mount}
			h.m.SetDesiredFull([]proto.AppDesiredState{spec})
			h.rec.waitState(t, proto.AppFailed, proto.ErrorAppMount)
			if h.driver.runCount() != 0 {
				t.Fatal("container created despite a bad mount")
			}
		})
	}
}

// The platform owns the app's data directories: on a fresh storage they,
// and the subdirectories an app binds, are created even when the container
// binds them read-only (a resident page reading what its jobs write).
func TestReadOnlyMountsOnAFreshStorageAreCreated(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	spec.Mounts = []proto.AppMount{
		{StorageID: 2, Rel: ".gpuworks/apps/evalscope", Target: "/data", ReadOnly: true},
		{StorageID: 2, Rel: ".gpuworks/apps/evalscope/" + testID + "/reports", Target: "/data/reports", ReadOnly: true},
	}
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	want := []runtime.Mount{
		{Source: h.dataDir(".gpuworks/apps/evalscope"), Target: "/data", ReadOnly: true},
		{Source: h.dataDir(".gpuworks/apps/evalscope/" + testID + "/reports"), Target: "/data/reports", ReadOnly: true},
	}
	if got := h.driver.lastRun().Mounts; !slices.Equal(got, want) {
		t.Fatalf("mounts = %+v, want %+v", got, want)
	}
	for _, rel := range []string{".gpuworks/apps/evalscope", ".gpuworks/apps/evalscope/" + testID, ".gpuworks/apps/evalscope/" + testID + "/reports"} {
		info, err := os.Stat(h.dataDir(rel))
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0o775 {
			t.Fatalf("%s: %v %v", rel, info, err)
		}
	}
}

// Refused mounts create nothing on the storage.
func TestRefusedMountsCreateNothing(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	spec.Mounts = []proto.AppMount{
		{StorageID: 2, Rel: ".gpuworks/apps/evalscope", Target: "/data"},
		{StorageID: 2, Rel: "files/elsewhere", Target: "/data/x", ReadOnly: true},
	}
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppFailed, proto.ErrorAppMount)
	if _, err := os.Stat(h.dataDir("files")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("files/ was created: %v", err)
	}
	if h.driver.runCount() != 0 {
		t.Fatal("container created")
	}
}

// A read-only storage cannot be given the directory: a read-only mount runs
// when the directory is there and fails when it is missing.
func TestReadOnlyMountOnAReadOnlyStorage(t *testing.T) {
	for name, present := range map[string]bool{"present": true, "missing": false} {
		t.Run(name, func(t *testing.T) {
			var h *harness
			h = newHarness(t, func(c *Config) {
				c.StorageRoot = func(uint) (storagefiles.Root, error) {
					return storagefiles.Root{Dir: h.storage, Ready: true}, nil
				}
			})
			spec := h.spec()
			spec.Mounts = []proto.AppMount{{StorageID: 2, Rel: ".gpuworks/apps/evalscope", Target: "/data", ReadOnly: true}}
			if present {
				mustMkdir(t, h.dataDir(".gpuworks/apps/evalscope"))
				h.m.SetDesiredFull([]proto.AppDesiredState{spec})
				h.rec.waitState(t, proto.AppRunning, "")
				return
			}
			h.m.SetDesiredFull([]proto.AppDesiredState{spec})
			h.rec.waitState(t, proto.AppFailed, proto.ErrorAppMount)
			if _, err := os.Stat(h.dataDir(".gpuworks")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("created on a read-only storage: %v", err)
			}
		})
	}
}

func TestMountOnStorageNotReadyOrReadOnly(t *testing.T) {
	for name, root := range map[string]func(string) (bool, bool){
		"not ready": func(string) (bool, bool) { return false, false },
		"read-only": func(string) (bool, bool) { return true, false },
	} {
		t.Run(name, func(t *testing.T) {
			var h *harness
			h = newHarness(t, func(c *Config) {
				c.StorageRoot = func(id uint) (storagefiles.Root, error) {
					ready, writable := root(h.storage)
					return storagefiles.Root{Dir: h.storage, Ready: ready, Writable: writable}, nil
				}
			})
			h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
			h.rec.waitState(t, proto.AppFailed, proto.ErrorAppMount)
		})
	}
}

// A hung storage fails the start through the mount guard's time limit.
func TestMountStorageGuardError(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.StorageDo = func(uint, string, time.Duration, func() error) error {
			return errors.New("storage 2 is unresponsive")
		}
	})
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppMount)
	if failed.Message == "" {
		t.Fatal("no message")
	}
}

func TestWebPortInUseFailsBeforeCreating(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(spec.WebPort))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppFailed, proto.ErrorAppPortInUse)
	if h.driver.runCount() != 0 {
		t.Fatal("container created on a taken port")
	}
}

func TestGatewayPortInUseFails(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(spec.GatewayPort))
	if err != nil {
		t.Fatal(err)
	}
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppPortInUse)
	if failed.Message == "" || h.driver.runCount() != 0 {
		t.Fatalf("failed = %+v, runs = %d", failed, h.driver.runCount())
	}
	// Freed: the retry gets it.
	_ = ln.Close()
	h.rec.waitState(t, proto.AppRunning, "")
}

func TestRuntimeRefusingTheContainerFailsStart(t *testing.T) {
	h := newHarness(t)
	h.driver.runErr = errors.New("docker: Error response from daemon: invalid mount config")
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppStart)
	if failed.Message != "docker: Error response from daemon: invalid mount config" {
		t.Fatalf("message = %q", failed.Message)
	}
}

func TestHealthProbeTimeoutIsUnhealthy(t *testing.T) {
	h := newHarness(t)
	h.web.setStatus(503)
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppUnhealthy)
	if failed.Message == "" {
		t.Fatal("no message")
	}
	// The failed container stays for its logs until the next try replaces it.
	if !h.driver.has(ContainerName(testID)) {
		t.Fatal("the unhealthy container was removed before anyone could read its logs")
	}
}

func TestTCPProbeWithoutHealthPath(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	spec.HealthPath = ""
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
}

func TestContainerExitingDuringStartFails(t *testing.T) {
	h := newHarness(t)
	h.driver.onRun = func(spec runtime.WorkloadSpec) { go h.driver.exit(spec.Name, 2) }
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppStart)
	if failed.Message != "container exited (code 2)" {
		t.Fatalf("message = %q", failed.Message)
	}
}

func TestExitedContainerIsRecreatedAfterBackoff(t *testing.T) {
	h := newHarness(t)
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	h.rec.waitState(t, proto.AppRunning, "")
	h.rec.reset()
	h.web.stop()
	h.driver.exit(ContainerName(testID), 1)
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppStart)
	if failed.Message != "container exited (code 1)" {
		t.Fatalf("message = %q", failed.Message)
	}
	h.rec.waitState(t, proto.AppRunning, "")
	if h.driver.runCount() != 2 {
		t.Fatalf("runs = %d, want the container recreated once", h.driver.runCount())
	}
}

// A runtime that cannot answer proves nothing: the running app is left alone.
func TestLivenessCheckErrorDoesNotRestart(t *testing.T) {
	h := newHarness(t)
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	h.rec.waitState(t, proto.AppRunning, "")
	h.rec.reset()
	h.driver.set(func(d *fakeDriver) { d.statusErr = errors.New("Cannot connect to the Docker daemon") })
	time.Sleep(150 * time.Millisecond)
	for _, st := range h.rec.snapshot() {
		if st.State == proto.AppFailed {
			t.Fatalf("reported %+v on a runtime error", st)
		}
	}
	if h.driver.runCount() != 1 {
		t.Fatalf("runs = %d", h.driver.runCount())
	}
}

func TestGenerationChangeRecreatesTheContainer(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	h.web.stop()
	spec.Generation = 2
	spec.Env = map[string]string{"EVALSCOPE_DEFAULT_API_KEY": "rotated"}
	h.m.ApplyUpdate([]proto.AppDesiredState{spec}, nil)
	h.rec.waitFor(t, "running generation 2", func(st proto.AppStatus) bool {
		return st.State == proto.AppRunning && st.Generation == 2
	})
	ws := h.driver.lastRun()
	if h.driver.runCount() != 2 || ws.Env["EVALSCOPE_DEFAULT_API_KEY"] != "rotated" {
		t.Fatalf("runs = %d, env = %v", h.driver.runCount(), ws.Env)
	}
	if got := h.driver.containers[ws.Name].labels[LabelGeneration]; got != "2" {
		t.Fatalf("generation label = %q", got)
	}
}

// The same spec again (a re-sync on a new connection) leaves the container
// alone and reports the current status again.
func TestSameSpecAgainKeepsTheContainerAndResends(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	h.rec.reset()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	if h.driver.runCount() != 1 {
		t.Fatalf("runs = %d, want the container kept", h.driver.runCount())
	}
}

func TestStopKeepsTheInstanceAndStartRunsItAgain(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	h.web.stop()
	spec.Running = false
	h.m.ApplyUpdate([]proto.AppDesiredState{spec}, nil)
	h.rec.waitState(t, proto.AppStopped, "")
	if h.driver.has(ContainerName(testID)) {
		t.Fatal("a stopped instance kept its container")
	}
	if !slices.Contains(h.m.IDs(), testID) {
		t.Fatal("a stopped instance was forgotten")
	}
	if _, err := os.Stat(h.dataDir(".gpuworks/apps/evalscope/" + testID)); err != nil {
		t.Fatalf("stopping lost the instance data: %v", err)
	}
	if conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(spec.GatewayPort)); err == nil {
		_ = conn.Close()
		t.Fatal("the gateway endpoint outlived the stop")
	}
	h.rec.reset()
	spec.Running = true
	h.m.ApplyUpdate([]proto.AppDesiredState{spec}, nil)
	h.rec.waitState(t, proto.AppRunning, "")
}

func TestStopFailureIsReportedAndRetried(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	h.driver.set(func(d *fakeDriver) { d.removeErr = 1 })
	spec.Running = false
	h.m.ApplyUpdate([]proto.AppDesiredState{spec}, nil)
	h.rec.waitState(t, proto.AppFailed, proto.ErrorAppStart)
	h.rec.waitState(t, proto.AppStopped, "")
}

func TestRemoveDeletesTheContainerAndForgetsTheInstance(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	h.m.ApplyUpdate(nil, []string{testID})
	h.rec.waitState(t, proto.AppStopped, "")
	eventually(t, "the instance to be forgotten", func() bool { return len(h.m.IDs()) == 0 })
	if h.driver.has(ContainerName(testID)) {
		t.Fatal("container survived the removal")
	}
	if _, ok := h.m.readMarker(testID); ok {
		t.Fatal("generation marker survived the removal")
	}
	if _, err := os.Stat(h.dataDir(".gpuworks/apps/evalscope/" + testID)); err != nil {
		t.Fatalf("removal deleted the instance data, which the server keeps: %v", err)
	}
}

// A full sync without the instance removes it too, and a failed removal is
// reported and retried rather than forgotten.
func TestRemovalFailureIsRetried(t *testing.T) {
	h := newHarness(t)
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	h.rec.waitState(t, proto.AppRunning, "")
	h.driver.set(func(d *fakeDriver) { d.removeErr = 2 })
	h.m.SetDesiredFull(nil)
	pending := h.rec.waitFor(t, "removal pending", func(st proto.AppStatus) bool {
		return st.State == proto.AppRemoving && st.Message != ""
	})
	if pending.ID != testID {
		t.Fatalf("pending = %+v", pending)
	}
	eventually(t, "the removal to succeed", func() bool { return len(h.m.IDs()) == 0 })
	if h.driver.has(ContainerName(testID)) {
		t.Fatal("container survived")
	}
}

// Removing an instance this agent never held still removes a container that
// outlived the desired state.
func TestRemovingAnUnknownInstanceRemovesItsContainer(t *testing.T) {
	h := newHarness(t)
	h.driver.containers[ContainerName(testID)] = &fakeContainer{running: true}
	h.m.ApplyUpdate(nil, []string{testID})
	eventually(t, "the container to go", func() bool { return !h.driver.has(ContainerName(testID)) })
}

// Removal while the image still downloads cancels the download.
func TestRemovalCancelsAPullInProgress(t *testing.T) {
	h := newHarness(t)
	h.driver.pullBlock = make(chan struct{})
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	h.rec.waitFor(t, "pulling", func(st proto.AppStatus) bool { return st.State == proto.AppPulling && st.Message != "" })
	eventually(t, "the pull to start", func() bool {
		h.driver.mu.Lock()
		defer h.driver.mu.Unlock()
		return len(h.driver.pulls) > 0
	})
	h.m.ApplyUpdate(nil, []string{testID})
	eventually(t, "the instance to be forgotten", func() bool { return len(h.m.IDs()) == 0 })
	if h.driver.runCount() != 0 {
		t.Fatal("a removed instance was started")
	}
}

// A new generation during a pull of the old one supersedes it at once.
func TestGenerationChangeCancelsAnAttempt(t *testing.T) {
	h := newHarness(t)
	block := make(chan struct{})
	h.driver.pullBlock = block
	spec := h.spec()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	eventually(t, "the pull to start", func() bool {
		h.driver.mu.Lock()
		defer h.driver.mu.Unlock()
		return len(h.driver.pulls) > 0
	})
	spec.Generation = 5
	spec.Image = "gpuworks/evalscope:1.15.0-r1"
	h.driver.set(func(d *fakeDriver) { d.pullBlock = nil })
	h.m.ApplyUpdate([]proto.AppDesiredState{spec}, nil)
	h.rec.waitFor(t, "generation 5 running", func(st proto.AppStatus) bool {
		return st.State == proto.AppRunning && st.Generation == 5
	})
	if got := h.driver.lastRun().Image; got != spec.Image {
		t.Fatalf("ran %q", got)
	}
	close(block)
}

func TestAdoptsTheRunningContainerOfTheSameGeneration(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	name := ContainerName(testID)
	h.driver.containers[name] = &fakeContainer{running: true, labels: map[string]string{LabelGeneration: "1"}}
	h.web.start(t, spec.WebPort)
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	if h.driver.runCount() != 0 || len(h.driver.removed) != 0 {
		t.Fatalf("adoption recreated the container: runs=%d removed=%v", h.driver.runCount(), h.driver.removed)
	}
	if conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(spec.GatewayPort)); err != nil {
		t.Fatalf("adopted instance has no gateway endpoint: %v", err)
	} else {
		_ = conn.Close()
	}
}

func TestRunningContainerOfAnotherGenerationIsReplaced(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	name := ContainerName(testID)
	h.driver.containers[name] = &fakeContainer{running: true, labels: map[string]string{LabelGeneration: "0"}}
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	if h.driver.runCount() != 1 || !slices.Contains(h.driver.removed, name) {
		t.Fatalf("runs=%d removed=%v", h.driver.runCount(), h.driver.removed)
	}
}

// Without labels (udocker) the marker the agent wrote decides adoption.
func TestAdoptionWithoutLabelsUsesTheMarker(t *testing.T) {
	h := newHarness(t)
	h.cfg.Driver = func() runtime.Driver { return noLabelDriver{h.driver} }
	m := New(h.cfg)
	t.Cleanup(m.Close)
	spec := h.spec()
	m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	if gen, ok := m.readMarker(testID); !ok || gen != 1 {
		t.Fatalf("marker = %d, %t", gen, ok)
	}
	// An agent restart: a new manager finds the container and the marker.
	m.Close()
	h.rec.reset()
	restarted := New(h.cfg)
	t.Cleanup(restarted.Close)
	restarted.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	if h.driver.runCount() != 1 {
		t.Fatalf("runs = %d, want the container adopted", h.driver.runCount())
	}
}

func TestHostProcessRuntimeIsUnsupported(t *testing.T) {
	h := newHarness(t)
	h.driver.name = proto.RuntimeDriverHost
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	h.rec.waitState(t, proto.AppFailed, proto.ErrorAppRuntimeUnsupported)
}

func TestNoRuntimeIsUnsupported(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Driver = func() runtime.Driver { return nil } })
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	h.rec.waitState(t, proto.AppFailed, proto.ErrorAppRuntimeUnsupported)
	if err := h.m.CleanupOrphans(context.Background()); err == nil {
		t.Fatal("orphan cleanup without a runtime reported success")
	}
}

func TestInvalidIDsAreIgnored(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	spec.ID = "../../etc"
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.m.ApplyUpdate([]proto.AppDesiredState{spec}, []string{"gpuworks-x"})
	if ids := h.m.IDs(); len(ids) != 0 {
		t.Fatalf("held %v", ids)
	}
}

func TestBackoffGrowsToItsCap(t *testing.T) {
	w := &worker{m: &Manager{cfg: Config{BackoffBase: 10 * time.Second, BackoffMax: 5 * time.Minute}}}
	var got []time.Duration
	for range 8 {
		got = append(got, w.backoff())
	}
	want := []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 160 * time.Second, 5 * time.Minute, 5 * time.Minute, 5 * time.Minute}
	if !slices.Equal(got, want) {
		t.Fatalf("backoff = %v", got)
	}
}
