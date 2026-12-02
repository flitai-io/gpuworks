//go:build docker

package l3

import (
	"context"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/agent/sandboxapi"
	"gpuworks.ai/gpuworks/internal/proto"
)

// ensureJobImage makes the small image the planted containers run available:
// present locally, else pulled once; skipped when neither works.
func ensureJobImage(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "image", "inspect", jobImage).Run(); err != nil {
		if out, err := exec.Command("docker", "pull", jobImage).CombinedOutput(); err != nil {
			skipDocker(t, &pullError{out: string(out), err: err})
		}
	}
}

// plant starts a container that stands for something on the node: it only
// idles. labels are k=v pairs.
func plant(t *testing.T, rig *appRig, name string, labels ...string) {
	t.Helper()
	args := []string{"run", "-d", "--name", name, "--network", "none"}
	for _, l := range labels {
		args = append(args, "--label", l)
	}
	// It ends on SIGTERM, as a well-behaved container does, so a graceful
	// stop does not wait out the runtime's grace period.
	args = append(args, jobImage, "sh", "-c", "trap 'exit 0' TERM; while true; do sleep 1; done")
	rig.own(name)
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("plant %s: %v: %s", name, err, out)
	}
}

// recordingSandbox is the real sandbox endpoint provider with Reclaim only
// recorded: it removes sandbox containers of every owner outside the keep set
// on the daemon, which on a shared daemon includes other agents' and other
// cases'. What the manager hands it is checked; the removal itself is
// covered by the sandbox endpoint's own cases.
type recordingSandbox struct {
	sandboxapi.Provider
	mu    sync.Mutex
	kept  []map[string]bool
	stops []string
}

func (s *recordingSandbox) Stop(id string) error {
	s.mu.Lock()
	s.stops = append(s.stops, id)
	s.mu.Unlock()
	return s.Provider.Stop(id)
}

func (s *recordingSandbox) Reclaim(_ context.Context, keep map[string]bool) error {
	copied := map[string]bool{}
	for id := range keep {
		copied[id] = true
	}
	s.mu.Lock()
	s.kept = append(s.kept, copied)
	s.mu.Unlock()
	return nil
}

// With orphan cleanup enabled a sync removes the app containers ("gwapp-")
// of instances the agent does not hold, with the sandbox containers they
// left; the instance it holds keeps its container and its sandbox
// containers, and nothing that is not an app container is touched: the
// containers of inference instances ("gpuworks-") and others stay. With the
// cleanup disabled nothing is removed.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppOrphanCleanup -v
func TestDockerAppOrphanCleanup(t *testing.T) {
	requireDocker(t)
	ensureJobImage(t)
	socket, ok := dockerdrv.LocalSocket()
	if !ok {
		skipDocker(t, errNoLocalSocket)
	}
	var sandbox *recordingSandbox
	rig := newAppRig(t, func(c *apps.Config) {
		sandbox = &recordingSandbox{Provider: sandboxapi.New(c.StateDir, socket, nil, slog.Default())}
		c.Sandbox = sandbox
	})

	held := newAppID(t)
	spec := rig.spec(t, held)
	spec.Sandbox = true
	spec.SandboxLimits = &proto.SandboxLimits{MemoryBytes: 64 << 20, MaxContainers: 2}
	orphan := newAppID(t)
	notAnID := "gwapp-l3-" + randomHex(t, 4)
	instance := "gpuworks-l3" + randomHex(t, 4)
	bystander := "l3-bystander-" + randomHex(t, 4)
	heldSandbox := "l3-held-sandbox-" + randomHex(t, 4)
	orphanSandbox := "l3-orphan-sandbox-" + randomHex(t, 4)
	t.Cleanup(func() {
		removeLabelled(proto.SandboxLabel + "=" + held)
		removeLabelled(proto.SandboxLabel + "=" + orphan)
	})
	plant(t, rig, apps.ContainerName(orphan), apps.LabelInstance+"="+orphan)
	plant(t, rig, notAnID)
	plant(t, rig, instance)
	plant(t, rig, bystander)
	plant(t, rig, orphanSandbox, proto.SandboxLabel+"="+orphan)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rig.m.ApplySync(ctx, []proto.AppDesiredState{spec}, false)
	rig.waitStatus(held, 90*time.Second, "running", runningGen(1))
	if status := rig.m.Capabilities(); !containsArg(status, proto.CapAppsSandbox) {
		t.Fatalf("capabilities = %v, want %s on a node with a local docker socket", status, proto.CapAppsSandbox)
	}
	plant(t, rig, heldSandbox, proto.SandboxLabel+"="+held)
	heldBefore := inspectContainer(t, apps.ContainerName(held)).ID

	t.Run("a_sync_without_orphan_cleanup_removes_nothing", func(t *testing.T) {
		for _, name := range []string{apps.ContainerName(orphan), notAnID, instance, bystander, orphanSandbox, heldSandbox} {
			if !containerExists(name) {
				t.Fatalf("%s was removed although orphan cleanup was off", name)
			}
		}
		sandbox.mu.Lock()
		defer sandbox.mu.Unlock()
		if len(sandbox.kept) != 0 {
			t.Fatalf("the sandbox was reclaimed with orphan cleanup off: %v", sandbox.kept)
		}
	})
	if t.Failed() {
		return
	}

	t.Run("a_sync_with_orphan_cleanup_removes_only_unheld_app_containers", func(t *testing.T) {
		rig.m.ApplySync(ctx, []proto.AppDesiredState{spec}, true)
		for _, gone := range []string{apps.ContainerName(orphan), notAnID, orphanSandbox} {
			if containerExists(gone) {
				t.Errorf("orphan %s survived the sweep", gone)
			}
		}
		for _, kept := range []string{instance, bystander, heldSandbox} {
			if !containerExists(kept) {
				t.Errorf("%s was removed by the app orphan sweep", kept)
			}
		}
		after := inspectContainer(t, apps.ContainerName(held))
		if after.ID != heldBefore || !after.State.Running {
			t.Fatalf("the held instance's container was replaced or stopped: %s -> %s running=%v", heldBefore, after.ID, after.State.Running)
		}
		if status, _, err := appHTTP(t, spec.WebPort, "/page"); err != nil || status != 200 {
			t.Fatalf("the held app after the sweep = %d %v", status, err)
		}
		sandbox.mu.Lock()
		stops := strings.Join(sandbox.stops, ",")
		sandbox.mu.Unlock()
		if !strings.Contains(stops, orphan) || strings.Contains(stops, held) {
			t.Fatalf("sandbox endpoints stopped for %q, want the orphan's and not %s", stops, held)
		}
		// The sandbox reclaim runs in the background: it is handed the
		// instances that ask for a sandbox, and only them.
		eventuallyTrue(t, 30*time.Second, "the sandbox reclaim", func() (bool, string) {
			sandbox.mu.Lock()
			defer sandbox.mu.Unlock()
			if len(sandbox.kept) == 0 {
				return false, "not called"
			}
			last := sandbox.kept[len(sandbox.kept)-1]
			return len(last) == 1 && last[held], strings.Join(keys(last), ",")
		})
	})
	if t.Failed() {
		return
	}

	t.Run("an_instance_removed_from_the_desired_state_goes_with_its_sandbox_containers", func(t *testing.T) {
		mark := rig.mark()
		rig.m.ApplySync(ctx, nil, true)
		rig.waitAfter(mark, held, 60*time.Second, "stopped", isState(proto.AppStopped))
		if containerExists(apps.ContainerName(held)) {
			t.Fatal("the removed instance's container is still there")
		}
		eventuallyTrue(t, 30*time.Second, "the removed instance's sandbox containers to go", func() (bool, string) {
			return !containerExists(heldSandbox), "still there"
		})
		if !containerExists(instance) || !containerExists(bystander) {
			t.Fatal("a container that is not an app container was removed")
		}
	})
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
