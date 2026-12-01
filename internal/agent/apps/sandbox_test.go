package apps

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/imagepull"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// fakeSandbox records what the runner asks of the sandbox endpoint and can be
// made to fail.
type fakeSandbox struct {
	mu         sync.Mutex
	dir        string
	startErr   error
	stopErr    error
	reclaimErr error
	started    []string
	stopped    []string
	limits     *proto.SandboxLimits
	containers int
	kept       map[string]bool
}

func (s *fakeSandbox) Start(id string, limits *proto.SandboxLimits) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = append(s.started, id)
	s.limits = limits
	if s.startErr != nil {
		return "", s.startErr
	}
	return s.dir, nil
}

func (s *fakeSandbox) Stop(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = append(s.stopped, id)
	return s.stopErr
}

func (s *fakeSandbox) Status(string) proto.AppSandboxStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.AppSandboxStatus{Available: true, Containers: s.containers, MemoryBytes: int64(s.containers) << 30}
}

func (s *fakeSandbox) Reclaim(_ context.Context, keep map[string]bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kept = keep
	return s.reclaimErr
}

func sandboxSpec(h *harness) proto.AppDesiredState {
	spec := h.spec()
	spec.Sandbox = true
	spec.SandboxLimits = &proto.SandboxLimits{MemoryBytes: 1 << 30, MaxContainers: 4}
	return spec
}

func TestSandboxEndpointIsBoundAndReported(t *testing.T) {
	sb := &fakeSandbox{dir: t.TempDir()}
	h := newHarness(t, func(c *Config) { c.Sandbox = sb })
	spec := sandboxSpec(h)
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	running := h.rec.waitState(t, proto.AppRunning, "")
	if running.Sandbox == nil || !running.Sandbox.Available {
		t.Fatalf("sandbox status = %+v", running.Sandbox)
	}
	ws := h.driver.lastRun()
	if ws.Env["DOCKER_HOST"] != "unix:///run/gpuworks-sandbox/docker.sock" {
		t.Fatalf("DOCKER_HOST = %q", ws.Env["DOCKER_HOST"])
	}
	if !slices.Contains(ws.Mounts, runtime.Mount{Source: sb.dir, Target: proto.SandboxSocketDir}) {
		t.Fatalf("mounts = %+v", ws.Mounts)
	}
	sb.mu.Lock()
	limits := sb.limits
	sb.mu.Unlock()
	if limits == nil || limits.MaxContainers != 4 {
		t.Fatalf("limits = %+v", limits)
	}

	// A change in the endpoint's containers is reported by the periodic check.
	sb.mu.Lock()
	sb.containers = 2
	sb.mu.Unlock()
	h.rec.waitFor(t, "two sandbox containers", func(st proto.AppStatus) bool {
		return st.Sandbox != nil && st.Sandbox.Containers == 2 && st.State == proto.AppRunning
	})

	// Full desired state: the endpoint may keep this instance's containers.
	if err := h.m.ReclaimSandboxes(context.Background()); err != nil {
		t.Fatal(err)
	}
	sb.mu.Lock()
	kept := sb.kept
	sb.mu.Unlock()
	if !kept[testID] || len(kept) != 1 {
		t.Fatalf("reclaim kept %v", kept)
	}

	h.m.ApplyUpdate(nil, []string{testID})
	eventually(t, "the sandbox to be stopped", func() bool {
		sb.mu.Lock()
		defer sb.mu.Unlock()
		return slices.Contains(sb.stopped, testID)
	})
}

// A sandbox that cannot start does not keep the app from running; the status
// says why there is none, and the app gets no DOCKER_HOST.
func TestSandboxStartFailureLeavesTheAppRunning(t *testing.T) {
	sb := &fakeSandbox{startErr: errors.New("upstream socket refused")}
	h := newHarness(t, func(c *Config) { c.Sandbox = sb })
	h.m.SetDesiredFull([]proto.AppDesiredState{sandboxSpec(h)})
	running := h.rec.waitState(t, proto.AppRunning, "")
	if running.Sandbox == nil || running.Sandbox.Available || !strings.Contains(running.Sandbox.Reason, "upstream socket refused") {
		t.Fatalf("sandbox = %+v", running.Sandbox)
	}
	if _, ok := h.driver.lastRun().Env["DOCKER_HOST"]; ok {
		t.Fatal("DOCKER_HOST set without an endpoint")
	}
}

func TestSandboxUnsupportedOrMissingIsReported(t *testing.T) {
	for name, tweak := range map[string]func(*Config){
		"no provider": func(c *Config) {},
		"not docker": func(c *Config) {
			c.Sandbox = &fakeSandbox{}
			c.SandboxSupported = func() (bool, string) { return false, "runtime udocker has no Docker API" }
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tweak)
			h.m.SetDesiredFull([]proto.AppDesiredState{sandboxSpec(h)})
			running := h.rec.waitState(t, proto.AppRunning, "")
			if running.Sandbox == nil || running.Sandbox.Available || running.Sandbox.Reason == "" {
				t.Fatalf("sandbox = %+v", running.Sandbox)
			}
			if err := h.m.ReclaimSandboxes(context.Background()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A failing endpoint cleanup is logged; the removal itself still completes.
func TestSandboxStopFailureDoesNotBlockRemoval(t *testing.T) {
	sb := &fakeSandbox{dir: t.TempDir(), stopErr: errors.New("docker rm: permission denied")}
	h := newHarness(t, func(c *Config) { c.Sandbox = sb })
	h.m.SetDesiredFull([]proto.AppDesiredState{sandboxSpec(h)})
	h.rec.waitState(t, proto.AppRunning, "")
	h.m.ApplyUpdate(nil, []string{testID})
	eventually(t, "the instance to be forgotten", func() bool { return len(h.m.IDs()) == 0 })
}

func TestReclaimErrorIsReturned(t *testing.T) {
	sb := &fakeSandbox{reclaimErr: errors.New("list containers: daemon unavailable")}
	h := newHarness(t, func(c *Config) { c.Sandbox = sb })
	if err := h.m.ReclaimSandboxes(context.Background()); err == nil {
		t.Fatal("reclaim error swallowed")
	}
}

func TestSandboxPullerPullsUnderTheRequestedName(t *testing.T) {
	driver := newFakeDriver()
	puller := SandboxPuller{Puller: imagepull.New(imagepull.Config{}), Driver: func() runtime.Driver { return driver }}
	var lines []string
	if err := puller.Pull(context.Background(), "python:3.12-slim", func(line string) { lines = append(lines, line) }); err != nil {
		t.Fatal(err)
	}
	if !driver.images["python:3.12-slim"] || len(lines) == 0 {
		t.Fatalf("images = %v, lines = %v", driver.images, lines)
	}
	// Already present: no second pull.
	if err := puller.Pull(context.Background(), "python:3.12-slim", nil); err != nil {
		t.Fatal(err)
	}
	if len(driver.pulls) != 1 {
		t.Fatalf("pulls = %v", driver.pulls)
	}
	driver.pullErr["missing:1"] = errors.New("manifest unknown")
	if err := puller.Pull(context.Background(), "missing:1", nil); err == nil {
		t.Fatal("failed pull reported success")
	}
	if err := (SandboxPuller{}).Pull(context.Background(), "x", nil); err == nil {
		t.Fatal("pull without a puller reported success")
	}
	noDriver := SandboxPuller{Puller: imagepull.New(imagepull.Config{}), Driver: func() runtime.Driver { return nil }}
	if err := noDriver.Pull(context.Background(), "x", nil); err == nil {
		t.Fatal("pull without a runtime reported success")
	}
}
