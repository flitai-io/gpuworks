package computecontainers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/ccguest"
	"gpuworks.ai/gpuworks/internal/agent/lxcfs"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Every container starts the platform's program, which runs the image's or the
// body's only when the body says so.
func TestWhatAContainerRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*proto.ComputeContainer)
		want   []string
	}{
		"nothing but the platform's": {func(s *proto.ComputeContainer) { s.RunProgram = false }, nil},
		"the image's program":        {func(s *proto.ComputeContainer) { s.Entrypoint, s.Command = nil, nil }, []string{"/entry", "serve", "--all"}},
		"the image's with a command": {func(s *proto.ComputeContainer) { s.Entrypoint, s.Command = nil, []string{"train"} }, []string{"/entry", "train"}},
		"another entrypoint":         {func(s *proto.ComputeContainer) { s.Entrypoint, s.Command = []string{"/mine"}, nil }, []string{"/mine"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			spec := h.spec()
			tc.change(&spec)
			h.apply(spec)
			h.rec.state(t, proto.ComputeContainerRunning, "")
			cc := h.lastRun()
			if got, want := slices.Concat(cc.Entrypoint, cc.Cmd), ccguest.Command(tc.want); !slices.Equal(got, want) || len(cc.Entrypoint) != 1 {
				t.Fatalf("runs %q %q, want %q", cc.Entrypoint, cc.Cmd, want)
			}
			mount := cc.Mounts[len(cc.Mounts)-1]
			if got, err := os.ReadFile(mount.Source); mount.Target != ccguest.Path || !mount.ReadOnly || err != nil || string(got) != "the agent" {
				t.Fatalf("mounts %+v with %q, %v", mount, got, err)
			}
			if info, err := os.Stat(mount.Source); err != nil || info.Mode().Perm() != 0o755 {
				t.Fatalf("mode = %v, %v", info, err)
			}
		})
	}
}

// The image committed from the container could not lose an entrypoint again.
func TestNoEntrypointWhereTheImageHasNone(t *testing.T) {
	h := newHarness(t)
	h.d.with(func() { h.d.noEntrypoint = true })
	spec := h.spec()
	spec.Entrypoint, spec.Command = nil, nil
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	if cc := h.lastRun(); len(cc.Entrypoint) != 0 || !slices.Equal(cc.Cmd, ccguest.Command([]string{"serve", "--all"})) {
		t.Fatalf("runs %q %q", cc.Entrypoint, cc.Cmd)
	}
}

// A container that runs keeps the file it was started with, so an unchanged
// one is not replaced; after an upgrade the next start gets the new one.
func TestTheGuestProgramFollowsTheAgent(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	path := filepath.Join(h.cfg.StateDir, "compute_containers", guestFile)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	h.restart()
	spec.Created = true
	h.sync(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	restart := func() {
		spec.Desired = proto.ComputeContainerDesiredStopped
		h.apply(spec)
		h.rec.state(t, proto.ComputeContainerStopped, "")
		spec.Desired, spec.Start = proto.ComputeContainerDesiredRunning, spec.Start+1
		h.apply(spec)
		h.rec.wait(t, "started again", func(st proto.ComputeContainerStatus) bool {
			return st.State == proto.ComputeContainerRunning && st.Start == spec.Start
		})
	}
	restart()
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Fatalf("an unchanged program was replaced (%v)", err)
	}
	if err := os.WriteFile(h.cfg.Executable, []byte("the next agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.restart()
	h.sync(spec)
	restart()
	if got, err := os.ReadFile(path); err != nil || string(got) != "the next agent" {
		t.Fatalf("the program is %q, %v", got, err)
	}
	if left, _ := filepath.Glob(path + ".*"); len(left) > 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestTheEndOfTheProgramIsReported(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	var pid int
	h.d.with(func() { pid = h.d.containers[ccName].pid })
	dir := filepath.Join(h.proc, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "comm"), []byte("gw-ended:137\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.rec.wait(t, "the program's end", func(st proto.ComputeContainerStatus) bool {
		return st.State == proto.ComputeContainerRunning && st.ProgramExitCode != nil && *st.ProgramExitCode == 137
	})
	spec.Desired = proto.ComputeContainerDesiredStopped
	h.apply(spec)
	h.rec.wait(t, "stopped without it", func(st proto.ComputeContainerStatus) bool {
		return st.State == proto.ComputeContainerStopped && st.ProgramExitCode == nil
	})
	spec.Desired, spec.Start = proto.ComputeContainerDesiredRunning, spec.Start+1
	h.apply(spec)
	h.rec.wait(t, "running anew", func(st proto.ComputeContainerStatus) bool {
		return st.State == proto.ComputeContainerRunning && st.Start == spec.Start && st.ProgramExitCode == nil
	})
}

// A running container is brought up to date each time it is looked at, by its
// own first process; that it cannot be does not disturb it.
func TestARunningContainerIsShownItsLimits(t *testing.T) {
	type call struct {
		pid int
		err error
	}
	calls := make(chan call, 64)
	h := newHarness(t, func(c *Config) {
		c.ShowLimits = func(pid int, verify func() error) (lxcfs.Shown, error) {
			select {
			case calls <- call{pid, verify()}:
			default:
			}
			return lxcfs.Shown{}, errors.New("no lxcfs for this container")
		}
	})
	spec := h.run(t)
	var pid int
	h.d.with(func() { pid = h.d.containers[ccName].pid })
	if err := os.MkdirAll(filepath.Join(h.proc, strconv.Itoa(pid)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.proc, strconv.Itoa(pid), "comm"), []byte("gw-init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		select {
		case got := <-calls:
			if got.pid != pid || got.err != nil {
				t.Fatalf("asked for process %d (%v), want %d", got.pid, got.err, pid)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("not asked")
		}
	}
	if err := stillInit(t.Context(), h.d, ccName, pid+1)(); err == nil {
		t.Error("another process passes for the container's first")
	}
	h.apply(spec)
	h.rec.wait(t, "still running, seeing the machine's", func(st proto.ComputeContainerStatus) bool {
		return st.State == proto.ComputeContainerRunning && st.LimitsHidden == proto.ComputeContainerLimitsHiddenAll
	})
	spec.Desired = proto.ComputeContainerDesiredStopped
	h.apply(spec)
	h.rec.wait(t, "stopped, seeing nothing", func(st proto.ComputeContainerStatus) bool {
		return st.State == proto.ComputeContainerStopped && st.LimitsHidden == ""
	})
}

// registryPuller answers for a registry; pulling is not expected.
type registryPuller struct {
	ImagePuller
	asked []proto.ImagePullCandidate
}

func (p *registryPuller) Program(_ context.Context, _ runtime.Driver, cands []proto.ImagePullCandidate) (entrypoint, cmd []string, err error) {
	p.asked = cands
	return nil, []string{"remote"}, nil
}

func TestAnImagesProgramIsReadWhereItIsNearest(t *testing.T) {
	h := newHarness(t)
	registry := &registryPuller{}
	h.m.cfg.Puller = registry
	got, err := h.m.ImageProgram(t.Context(), proto.ComputeContainerImageProgramParams{Image: "example/dev:1"})
	if err != nil || !slices.Equal(slices.Concat(got.Entrypoint, got.Cmd), []string{"/entry", "serve", "--all"}) || registry.asked != nil {
		t.Fatalf("an image the node has: %+v, %v, asked for %v", got, err, registry.asked)
	}
	for _, candidates := range [][]proto.ImagePullCandidate{nil, {{Ref: "mirror/other:1"}}} {
		got, err = h.m.ImageProgram(t.Context(), proto.ComputeContainerImageProgramParams{Image: "example/other:1", ImagePullCandidates: candidates})
		want := "example/other:1"
		if candidates != nil {
			want = candidates[0].Ref
		}
		if err != nil || !slices.Equal(got.Cmd, []string{"remote"}) || len(registry.asked) != 1 || registry.asked[0].Ref != want {
			t.Fatalf("an image the node has not: %+v, %v, asked for %v", got, err, registry.asked)
		}
	}
}
