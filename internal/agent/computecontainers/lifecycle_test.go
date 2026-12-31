package computecontainers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/ccguest"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

func running(st proto.ComputeContainerStatus) bool { return st.State == proto.ComputeContainerRunning }

func TestCreatedOnceWithItsNetworkLimitsAccessAndCards(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	cc := h.lastRun()
	if cc.Name != ccName || cc.HostNetwork || len(cc.Ports) != 0 || cc.Network != "gpuworks-compute-containers" || cc.Hostname != "alice-dev" || !cc.KeepStdin {
		t.Fatalf("workload = %+v", cc)
	}
	if cc.Resources.CPUMillis != 4000 || cc.Resources.MemoryBytes != 8<<30 || cc.Resources.PidsLimit != 4096 || cc.Resources.OOMScoreAdj >= 0 || cc.ShmBytes != 1<<30 {
		t.Fatalf("limits = %+v shm %d", cc.Resources, cc.ShmBytes)
	}
	for k, v := range map[string]string{
		envID: ccID, envName: "alice-dev", envGPUIndexes: "1,3",
		envVolumeDir: "/workspace", "JUPYTER_TOKEN": "t", "TZ": "Asia/Shanghai",
	} {
		if cc.Env[k] != v {
			t.Fatalf("env %s = %q, want %q", k, cc.Env[k], v)
		}
	}
	for k, v := range cc.Env {
		if strings.Contains(v, "ssh-ed25519") {
			t.Fatalf("access leaked into env %s", k)
		}
	}
	if cc.Labels[LabelGeneration] != "1" || cc.Labels[LabelBinding] != "1" {
		t.Fatalf("workload = %+v", cc)
	}
	if len(cc.Mounts) != 3 || cc.Mounts[1].Target != proto.ComputeContainerAccessDir || !cc.Mounts[1].ReadOnly {
		t.Fatalf("mounts = %+v", cc.Mounts)
	}
	if info, err := os.Stat(cc.Mounts[0].Source); err != nil || info.Mode().Perm() != 0o775 {
		t.Fatalf("data volume: %v %v", info, err)
	}
	if idents, _ := h.m.Cards(); !slices.Equal(idents, []string{"GPU-b", "GPU-d"}) {
		t.Fatalf("cards = %v", idents)
	}
	h.apply(spec)
	h.sync(spec)
	eventually(t, "resent status", func() bool { return len(h.rec.list()) > 2 })
	if n := h.runCount(); n != 1 {
		t.Fatalf("runs after re-apply = %d", n)
	}
}

func TestOnlyAPrivilegedContainerIsRunWithTheHostsPowers(t *testing.T) {
	for _, privileged := range []bool{false, true} {
		h := newHarness(t)
		h.host.resolv = "nameserver 127.0.0.53\nnameserver 10.0.0.2\nnameserver 10.0.0.3\n"
		spec := h.spec()
		spec.Privileged = privileged
		h.apply(spec)
		h.rec.wait(t, "running", running)
		if got := slices.Contains(h.lastRun().DockerArgs, "--privileged"); got != privileged {
			t.Errorf("run with --privileged: %v, want %v", got, privileged)
		}
		want := ""
		if privileged {
			want = "10.0.0.2,10.0.0.3"
		}
		if got := h.lastRun().Env[ccguest.DNSEnv]; got != want {
			t.Errorf("privileged %v: told of the DNS servers %q, want %q", privileged, got, want)
		}
	}
}

func TestAccessChangesInARunningContainerWithoutRestart(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	if got := h.accessFile(t, "authorized_keys"); got != "ssh-ed25519 AAA alice\n" {
		t.Fatalf("keys = %q", got)
	}
	for path, mode := range map[string]os.FileMode{
		"compute_containers":                                     0o700,
		"compute_containers/access/" + ccID:                      0o755,
		"compute_containers/access/" + ccID + "/authorized_keys": 0o644,
	} {
		info, err := os.Stat(filepath.Join(h.cfg.StateDir, path))
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("%s: %v %v, want %v", path, info, err, mode)
		}
	}
	before, _ := os.Stat(filepath.Join(h.cfg.StateDir, "compute_containers", "access", ccID))
	stops, starts := h.d.count("stop"), h.d.count("start")
	spec.Access = proto.ComputeContainerAccess{AuthorizedKeys: []string{"ssh-rsa BBB bob"}, WebPasswordHash: "sha256:aa:bb"}
	h.apply(spec)
	// Written before the call returns, in the same directory.
	if h.accessFile(t, "authorized_keys") != "ssh-rsa BBB bob\n" || h.accessFile(t, "web_password_hash") != "sha256:aa:bb" {
		t.Fatal("access not rewritten")
	}
	after, _ := os.Stat(filepath.Join(h.cfg.StateDir, "compute_containers", "access", ccID))
	if !os.SameFile(before, after) {
		t.Fatal("the bound directory was replaced")
	}
	time.Sleep(30 * time.Millisecond)
	if h.d.count("stop") != stops || h.d.count("start") != starts || h.runCount() != 1 {
		t.Fatal("a change of access restarted the container")
	}
}

func TestStopKeepsTheFilesAndStartResumes(t *testing.T) {
	h := newHarness(t)
	spec := h.stopped(t)
	if !h.has() {
		t.Fatal("stop removed the container")
	}
	if idents, _ := h.m.Cards(); len(idents) != 0 {
		t.Fatalf("stopped cards = %v", idents)
	}
	spec.Desired = proto.ComputeContainerDesiredRunning
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	if h.file("/root/notes.txt") != "hello" || h.runCount() != 1 || h.d.count("start") != 1 {
		t.Fatalf("file %q, runs %d, starts %d", h.file("/root/notes.txt"), h.runCount(), h.d.count("start"))
	}
}

func TestAStoppingComputeContainerKeepsItsCardsUntilItStopped(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	h.setFail("stop", errors.New("daemon busy"))
	spec.Desired, spec.GPUIndexes, spec.GPUIdents = proto.ComputeContainerDesiredStopped, nil, nil
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerStopping, "")
	if idents, _ := h.m.Cards(); !slices.Equal(idents, []string{"GPU-b", "GPU-d"}) {
		t.Fatalf("cards while stopping = %v", idents)
	}
	h.setFail("stop", nil)
	h.rec.state(t, proto.ComputeContainerStopped, "")
	if idents, _ := h.m.Cards(); len(idents) != 0 {
		t.Fatalf("cards after stop = %v", idents)
	}
}

func TestRecreateDiscardsTheWritableLayer(t *testing.T) {
	h := newHarness(t)
	spec := h.stopped(t)
	spec.Generation = 2
	h.apply(spec)
	st := h.rec.wait(t, "stopped gen 2", func(st proto.ComputeContainerStatus) bool {
		return st.State == proto.ComputeContainerStopped && st.Generation == 2
	})
	if h.has() || st.Container {
		t.Fatal("a stopped recreate keeps the old container")
	}
	spec.Desired = proto.ComputeContainerDesiredRunning
	h.apply(spec)
	h.rec.wait(t, "running gen 2", func(st proto.ComputeContainerStatus) bool { return running(st) && st.Generation == 2 })
	if h.file("/root/notes.txt") != "" {
		t.Fatal("the file survived a recreate")
	}
}

func TestAdoptedAfterAnAgentRestart(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	h.restart()
	spec.Created, spec.Start = true, 0
	h.sync(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	if h.runCount() != 1 || h.d.count("stop") != 0 {
		t.Fatalf("adoption: runs %d, stops %d", h.runCount(), h.d.count("stop"))
	}
}

func TestALostContainerIsNeverCreatedAgain(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	h.d.with(func() { delete(h.d.containers, ccName) })
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerLost)
	// With only the marker, then with only the server's word.
	h.restart()
	h.sync(spec)
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerLost)
	h.restart()
	h.m.dropMarker(ccID)
	spec.Created = true
	h.sync(spec)
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerLost)
	if h.runCount() != 1 {
		t.Fatalf("runs = %d", h.runCount())
	}
}

func TestAnUnreadableMarkerNeverCreates(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	h.m.Close()
	h.d.with(func() { delete(h.d.containers, ccName) })
	if err := os.WriteFile(filepath.Join(h.cfg.StateDir, "compute_containers", ccID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.restart()
	h.sync(spec)
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerStart)
	if h.runCount() != 1 {
		t.Fatalf("runs = %d", h.runCount())
	}
}

func TestAContainerThatEndsIsNotStartedAgain(t *testing.T) {
	for code, oom := range map[string]bool{proto.ErrorComputeContainerExited: false, proto.ErrorComputeContainerOOM: true} {
		t.Run(code, func(t *testing.T) {
			h := newHarness(t)
			spec := h.run(t)
			spec.Start = 1
			h.apply(spec)
			h.rec.wait(t, "restarted", func(st proto.ComputeContainerStatus) bool { return running(st) && st.Start == 1 })
			starts := h.d.count("start")
			h.d.with(func() {
				c := h.d.containers[ccName]
				c.running, c.exitCode, c.oom = false, 137, oom
			})
			h.rec.state(t, proto.ComputeContainerFailed, code)
			if idents, _ := h.m.Cards(); len(idents) != 0 {
				t.Fatalf("a failed compute container's cards = %v", idents)
			}
			// The same body again, then a new start.
			h.apply(spec)
			time.Sleep(30 * time.Millisecond)
			if h.d.count("start") != starts {
				t.Fatal("started behind the user's back")
			}
			h.rec.reset()
			spec.Start = 2
			h.apply(spec)
			h.rec.wait(t, "running", func(st proto.ComputeContainerStatus) bool { return running(st) && st.Start == 2 && st.Container })
		})
	}
}

func TestANewStartOfARunningContainerRestartsIt(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	spec.Start = 5
	h.apply(spec)
	h.rec.wait(t, "running after the restart", func(st proto.ComputeContainerStatus) bool { return running(st) && st.Start == 5 })
	if h.d.count("stop") != 1 || h.d.count("start") != 1 {
		t.Fatalf("stops %d starts %d", h.d.count("stop"), h.d.count("start"))
	}
}

func TestStartFailuresAreCodedAndRetriedByANewStart(t *testing.T) {
	boom := errors.New("boom")
	cases := map[string]struct {
		code   string
		broken func(h *harness, spec *proto.ComputeContainer)
	}{
		"grant":   {proto.ErrorComputeContainerDevices, func(h *harness, _ *proto.ComputeContainer) { h.grantErr = boom }},
		"run":     {proto.ErrorComputeContainerStart, func(h *harness, _ *proto.ComputeContainer) { h.d.fail["run"] = boom }},
		"network": {proto.ErrorComputeContainerNetwork, func(h *harness, _ *proto.ComputeContainer) { h.host.netErr = boom }},
		"pull": {proto.ErrorComputeContainerImagePull, func(h *harness, s *proto.ComputeContainer) {
			s.Image = "example/missing:1"
			h.d.fail["pull"] = errors.New("manifest unknown")
		}},
		"storage": {proto.ErrorComputeContainerMount, func(_ *harness, s *proto.ComputeContainer) { s.Mounts[0].StorageID = 9 }},
		"model": {proto.ErrorComputeContainerModelUnavailable, func(_ *harness, s *proto.ComputeContainer) {
			s.Models = []proto.ComputeContainerModelMount{{Name: "q", HostPath: "/nowhere/q", Target: "/models/q"}}
		}},
		"no cpu":    {proto.ErrorComputeContainerStart, func(_ *harness, s *proto.ComputeContainer) { s.CPUMillis = 0 }},
		"no memory": {proto.ErrorComputeContainerStart, func(_ *harness, s *proto.ComputeContainer) { s.MemoryBytes = 0 }},
		"no pids":   {proto.ErrorComputeContainerStart, func(_ *harness, s *proto.ComputeContainer) { s.PidsLimit = 0 }},
		"no shm":    {proto.ErrorComputeContainerStart, func(_ *harness, s *proto.ComputeContainer) { s.ShmBytes = 0 }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			spec := h.spec()
			h.d.with(func() { h.host.mu.Lock(); defer h.host.mu.Unlock(); tc.broken(h, &spec) })
			h.apply(spec)
			h.rec.state(t, proto.ComputeContainerFailed, tc.code)
			if h.has() {
				t.Fatal("a container was left")
			}
			// Put right and started again: created, not reported lost.
			h.d.with(func() { h.d.fail = map[string]error{} })
			h.mu.Lock()
			h.grantErr = nil
			h.mu.Unlock()
			h.host.mu.Lock()
			h.host.netErr = nil
			h.host.mu.Unlock()
			good := h.spec()
			good.Start = 1
			h.apply(good)
			h.rec.state(t, proto.ComputeContainerRunning, "")
		})
	}
}

// After a reboot the node's containers are to run before its storages are
// mounted: the start waits, and needs nobody to start it again.
func TestAStartWaitsForTheStorage(t *testing.T) {
	var ready atomic.Bool
	h := newHarness(t, func(c *Config) {
		root := c.StorageRoot
		c.StorageRoot = func(id uint) (storagefiles.Root, error) {
			r, err := root(id)
			r.Ready = ready.Load()
			return r, err
		}
	})
	h.apply(h.spec())
	if st := h.rec.state(t, proto.ComputeContainerStarting, proto.ErrorComputeContainerStorageNotReady); st.Container {
		t.Fatalf("a container is reported: %+v", st)
	}
	ready.Store(true)
	h.rec.state(t, proto.ComputeContainerRunning, "")

	spec := h.spec()
	spec.Desired = proto.ComputeContainerDesiredStopped
	h.rec.reset()
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerStopped, "")
	ready.Store(false)
	spec.Desired = proto.ComputeContainerDesiredRunning
	h.rec.reset()
	h.apply(spec)
	if st := h.rec.state(t, proto.ComputeContainerStarting, proto.ErrorComputeContainerStorageNotReady); !st.Container {
		t.Fatalf("the container that is there is not reported: %+v", st)
	}
	spec.Desired = proto.ComputeContainerDesiredStopped // the user gives up
	h.rec.reset()
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerStopped, "")
	if h.d.count("start") != 0 {
		t.Fatal("started without its volume")
	}
}

func TestAStartWaitsForAModelOnlySoLong(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.ModelWait = time.Hour })
	spec := h.spec()
	dir := filepath.Join(t.TempDir(), "q")
	spec.Models = []proto.ComputeContainerModelMount{{Name: "q", HostPath: dir, Target: "/models/q"}}
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerStarting, proto.ErrorComputeContainerModelUnavailable)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	h.rec.state(t, proto.ComputeContainerRunning, "")
}

func TestAStartRefusedByTheRuntimeKeepsTheContainer(t *testing.T) {
	h := newHarness(t)
	spec := h.stopped(t)
	h.setFail("start", errors.New("cannot start"))
	spec.Desired = proto.ComputeContainerDesiredRunning
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerStart)
	if h.file("/root/notes.txt") != "hello" {
		t.Fatal("files lost")
	}
}

func TestARuntimeThatCannotRunComputeContainers(t *testing.T) {
	h := newHarness(t)
	h.m.Close()
	// Docker's plain driver, without what compute containers need of it.
	h.cfg.Driver = func() runtime.Driver { return struct{ runtime.Driver }{h.d} }
	h.start()
	if h.m.Supported(t.Context()) {
		t.Fatal("supported")
	}
	h.apply(h.spec())
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerRuntimeUnsupported)
}

func TestSupported(t *testing.T) {
	if !newHarness(t).m.Supported(t.Context()) {
		t.Fatal("a capable node is not supported")
	}
	for name, tweak := range map[string]func(*Config){
		"not root": func(c *Config) { c.Privileged = func() bool { return false } },
		"no limits": func(c *Config) {
			c.ResourceLimits = func(context.Context) string { return proto.ErrorResourceLimitsCgroupUnavailable }
		},
		"no grants": func(c *Config) { c.GrantDevices = nil },
	} {
		if newHarness(t, tweak).m.Supported(t.Context()) {
			t.Errorf("%s: supported", name)
		}
	}
}

func TestCancelledAttemptsGiveWayToTheNewBody(t *testing.T) {
	h := newHarness(t)
	h.d.with(func() { h.d.block["pull"] = make(chan struct{}) })
	spec := h.spec()
	spec.Image = "example/slow:1"
	h.apply(spec)
	h.rec.wait(t, "pulling", func(st proto.ComputeContainerStatus) bool { return st.State == proto.ComputeContainerPulling })
	spec.Desired = proto.ComputeContainerDesiredDeleted
	h.apply(spec)
	h.rec.wait(t, "removed", func(st proto.ComputeContainerStatus) bool { return st.Removed })
	for _, st := range h.rec.list() {
		if st.State == proto.ComputeContainerFailed {
			t.Fatalf("a superseded pull failed the compute container: %+v", st)
		}
	}
}

func TestDeleteRemovesContainerImagesAccessAndMarkerButKeepsTheVolume(t *testing.T) {
	h := newHarness(t)
	spec := h.stopped(t)
	spec.Desired, spec.Binding = proto.ComputeContainerDesiredRunning, 2
	h.apply(spec)
	h.rec.wait(t, "rebound", func(st proto.ComputeContainerStatus) bool { return running(st) && st.Binding == 2 })
	volume := h.lastRun().Mounts[0].Source
	h.setFail("remove", errors.New("device busy"))
	spec.Desired = proto.ComputeContainerDesiredDeleted
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerDeleting, "")
	eventually(t, "retrying the removal", func() bool { return h.d.count("remove") > 3 })
	for _, st := range h.rec.list() {
		if st.Removed {
			t.Fatal("reported removed while the container stays")
		}
	}
	h.setFail("remove", nil)
	h.rec.wait(t, "removed", func(st proto.ComputeContainerStatus) bool { return st.Removed })
	if h.has() || !slices.Contains(h.d.removedImg, proto.ComputeContainerBindingImage(ccID, 2)) {
		t.Fatalf("container %t, removed images %v", h.has(), h.d.removedImg)
	}
	for _, path := range []string{"compute_containers/" + ccID + ".json", "compute_containers/access/" + ccID} {
		if _, err := os.Stat(filepath.Join(h.cfg.StateDir, path)); !os.IsNotExist(err) {
			t.Fatalf("%s kept: %v", path, err)
		}
	}
	if _, err := os.Stat(volume); err != nil {
		t.Fatalf("data volume: %v", err)
	}
}

func TestAContainerNobodyNamesIsLeftAlone(t *testing.T) {
	h := newHarness(t)
	h.run(t)
	h.sync()
	if len(h.m.IDs()) != 0 {
		t.Fatalf("ids = %v", h.m.IDs())
	}
	time.Sleep(20 * time.Millisecond)
	if !h.has() || h.d.count("remove") != 0 || h.d.count("stop") != 0 {
		t.Fatal("an unnamed container was touched")
	}
}

func TestSharedMountsRefuseLinksAndReservedPaths(t *testing.T) {
	for _, tc := range []struct{ rel, want string }{
		{"", "kept by the platform"},
		{".gpuworks/x", "kept by the platform"},
		{"Qwen/.Qwen3.gpuworks-sync-1", "kept by the platform"},
		{"shared/../.gpuworks", ".."},
		{"shared/link", "symbolic link"},
		{"shared/missing", "no such file"},
	} {
		h := newHarness(t)
		for _, dir := range []string{".gpuworks/x", "shared", "Qwen/.Qwen3.gpuworks-sync-1"} {
			if err := os.MkdirAll(filepath.Join(h.storage, dir), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(h.storage, "shared", "link")); err != nil {
			t.Fatal(err)
		}
		spec := h.spec()
		spec.Mounts = []proto.ComputeContainerMount{{StorageID: 2, Rel: tc.rel, Target: "/x"}}
		h.apply(spec)
		st := h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerMount)
		if !strings.Contains(st.Message, tc.want) || h.runCount() != 0 {
			t.Errorf("%q: message %q, want %q", tc.rel, st.Message, tc.want)
		}
	}
}

func TestADataVolumeSwappedForALinkIsNotStarted(t *testing.T) {
	h := newHarness(t)
	spec := h.stopped(t)
	volume := filepath.Join(h.storage, "volumes")
	if err := os.RemoveAll(volume); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), volume); err != nil {
		t.Fatal(err)
	}
	spec.Desired = proto.ComputeContainerDesiredRunning
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerMount)
	if h.d.count("start") != 0 {
		t.Fatal("started")
	}
}

func TestHostnames(t *testing.T) {
	for name, want := range map[string]string{
		"alice-dev": "alice-dev", "alice_dev 2": "alice-dev-2", "机器": ccID, "-x-": "x",
		strings.Repeat("a", 70): strings.Repeat("a", 63),
	} {
		if got := hostname(proto.ComputeContainer{ID: ccID, Name: name}); got != want {
			t.Errorf("hostname(%q) = %q, want %q", name, got, want)
		}
	}
}

// A new data volume is usable by the image's user; an existing one is left
// as it is.
func TestANewVolumeDirectoryIsWritableByTheImagesUser(t *testing.T) {
	for name, tc := range map[string]struct {
		uid     int
		err     error
		mode    os.FileMode
		ownedBy int
	}{
		"root":        {uid: 0, mode: 0o775, ownedBy: os.Getuid()},
		"the agent's": {uid: os.Getuid(), mode: 0o775, ownedBy: os.Getuid()},
		"unknown":     {err: errors.New("no /etc/passwd"), mode: 0o777 | os.ModeSticky, ownedBy: os.Getuid()},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.d.imageUID, h.d.fail["imageuser"] = tc.uid, tc.err
			h.run(t)
			info, err := os.Stat(filepath.Join(h.storage, "volumes", "alice"))
			if err != nil || info.Mode()&(os.ModePerm|os.ModeSticky) != tc.mode || int(info.Sys().(*syscall.Stat_t).Uid) != tc.ownedBy {
				t.Fatalf("volume = %v %v, want %v", info.Mode(), err, tc.mode)
			}
		})
	}
	t.Run("another user", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("needs a user that cannot give a directory away")
		}
		h := newHarness(t)
		h.d.imageUID = os.Getuid() + 1
		h.run(t)
		// The change of owner is refused: writable by everyone instead.
		info, err := os.Stat(filepath.Join(h.storage, "volumes", "alice"))
		if err != nil || info.Mode()&(os.ModePerm|os.ModeSticky) != 0o777|os.ModeSticky {
			t.Fatalf("volume = %v %v", info.Mode(), err)
		}
	})
	t.Run("existing", func(t *testing.T) {
		h := newHarness(t)
		volume := filepath.Join(h.storage, "volumes", "alice")
		if err := os.MkdirAll(volume, 0o700); err != nil {
			t.Fatal(err)
		}
		h.run(t)
		if info, _ := os.Stat(volume); info.Mode().Perm() != 0o700 || h.d.count("imageuser") != 0 {
			t.Fatalf("an existing volume was changed: %v", info.Mode())
		}
	})
}
