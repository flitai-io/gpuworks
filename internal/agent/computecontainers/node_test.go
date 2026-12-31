package computecontainers

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestTheFilterFollowsThePolicyAndItsFailureDoesNotStopContainers(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.FilterEvery = 10 * time.Millisecond })
	h.host.mu.Lock()
	h.host.filterErr = errors.New("iptables: Permission denied")
	h.host.mu.Unlock()
	spec := h.spec()
	h.apply(spec)
	st := h.rec.state(t, proto.ComputeContainerRunning, "")
	if !strings.Contains(st.Unisolated, "Permission denied") {
		t.Fatalf("unisolated = %q", st.Unisolated)
	}
	h.rec.reset()
	h.host.mu.Lock()
	h.host.filterErr = nil
	h.host.mu.Unlock()
	h.rec.wait(t, "isolated", func(st proto.ComputeContainerStatus) bool {
		return st.State == proto.ComputeContainerRunning && st.Unisolated == ""
	})
	// Re-applied while the compute container exists, and on a change of policy.
	n := h.host.restoreCount()
	eventually(t, "applying periodically", func() bool { return h.host.restoreCount() > n+2 })
	h.m.ApplyUpdate(context.Background(), nil, &proto.ComputeContainerNetwork{Pool: "100.96.0.0/16", ComputeContainerReach: proto.ComputeContainerReach{Deny: []string{"10.1.0.0/16", "nonsense"}}, NodePorts: []int{8800}})
	eventually(t, "the new policy", func() bool {
		h.host.mu.Lock()
		defer h.host.mu.Unlock()
		last := h.host.restores[len(h.host.restores)-1]
		return strings.Contains(last, "10.1.0.0/16") && strings.Contains(last, "8800")
	})
	h.rec.wait(t, "the bad prefix", func(st proto.ComputeContainerStatus) bool { return strings.Contains(st.Unisolated, "nonsense") })
}

func TestAContainerWithAReachOfItsOwnIsFilteredByItsAddress(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.FilterEvery = time.Hour })
	spec := h.run(t)
	last := func() string {
		h.host.mu.Lock()
		defer h.host.mu.Unlock()
		return h.host.restores[len(h.host.restores)-1]
	}
	if strings.Contains(last(), "-s ") {
		t.Fatalf("a rule for one container without a reach of its own:\n%s", last())
	}
	h.host.mu.Lock()
	h.host.addresses = "/" + ccName + " true 100.96.0.5 \n"
	h.host.mu.Unlock()
	spec.Reach = &proto.ComputeContainerReach{Deny: []string{"0.0.0.0/0"}}
	h.apply(spec)
	eventually(t, "its rules, without a restart", func() bool {
		return strings.Contains(last(), "-s 100.96.0.5/32 -d 128.0.0.0/2") || strings.Contains(last(), "-s 100.96.0.5/32 -d 0.0.0.0/0")
	})
	spec.Reach = nil
	h.apply(spec)
	eventually(t, "the site's again", func() bool { return !strings.Contains(last(), "-s ") })
	h.host.mu.Lock()
	h.host.addresses = "/" + ccName + " true  \n"
	h.host.mu.Unlock()
	spec.Reach = &proto.ComputeContainerReach{Deny: []string{"0.0.0.0/0"}}
	h.apply(spec)
	h.rec.wait(t, "that its rules are not in force", func(st proto.ComputeContainerStatus) bool { return strings.Contains(st.Unisolated, "address") })
}

func TestNoFilterWithoutComputeContainers(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.FilterEvery = 5 * time.Millisecond })
	h.sync()
	time.Sleep(30 * time.Millisecond)
	if n := h.host.restoreCount(); n != 0 {
		t.Fatalf("restores = %d", n)
	}
}

func TestTheVolumeQuota(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	st := h.rec.state(t, proto.ComputeContainerRunning, "")
	if !st.VolumeQuota {
		t.Fatalf("status = %+v", st)
	}
	id := projectID(ccID)
	if id < quotaProjectBase || id >= 2*quotaProjectBase || id == projectID("cc-ffffffffffff") {
		t.Fatalf("project = %d", id)
	}
	spec.Mounts = slices.Clone(spec.Mounts) // the manager holds the applied body
	spec.Mounts[0].LimitBytes = 2 << 30
	h.apply(spec)
	eventually(t, "the new limit", func() bool {
		h.quota.mu.Lock()
		defer h.quota.mu.Unlock()
		return len(h.quota.calls) == 2 && strings.HasSuffix(h.quota.calls[1], " 2147483648")
	})
}

func TestAVolumeWithoutQuotaSupportRunsAndSaysSo(t *testing.T) {
	h := newHarness(t)
	h.quota.err = errors.New("not xfs")
	h.run(t)
	if st := h.rec.state(t, proto.ComputeContainerRunning, ""); st.VolumeQuota {
		t.Fatal("quota claimed")
	}
}

func TestDiskUseIsMeasuredAtABoundedRate(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.MeasureTick = 2 * time.Millisecond })
	h.d.block["run"] = make(chan struct{})
	spec := h.spec()
	h.apply(spec)
	eventually(t, "running the container", func() bool { return h.d.count("run") == 1 })
	volume := filepath.Join(h.storage, "volumes", "alice")
	if err := os.WriteFile(filepath.Join(volume, "data"), bytes.Repeat([]byte("x"), 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	close(h.d.block["run"])
	st := h.rec.wait(t, "sizes", func(st proto.ComputeContainerStatus) bool { return st.VolumeBytes != nil && st.SystemDiskBytes != nil })
	if *st.VolumeBytes < 1<<20 {
		t.Fatalf("volume = %d", *st.VolumeBytes)
	}
	time.Sleep(30 * time.Millisecond)
	if n := h.d.count("size"); n != 1 {
		t.Fatalf("measured %d times within the period", n)
	}
}

func TestADeleteCancelsTheMeasurement(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.MeasureTick = 2 * time.Millisecond })
	h.d.block["size"] = make(chan struct{}) // only its context ends it
	spec := h.run(t)
	eventually(t, "measuring", func() bool { return h.d.count("size") == 1 })
	spec.Desired = proto.ComputeContainerDesiredDeleted
	h.apply(spec)
	h.rec.wait(t, "removed", func(st proto.ComputeContainerStatus) bool { return st.Removed })
}

func TestDialingIntoTheContainer(t *testing.T) {
	h := newHarness(t)
	h.run(t)
	conn, reply := h.m.DialTunnel(t.Context(), ccID, 22)
	if conn == nil || reply.Code != "" {
		t.Fatalf("reply = %+v", reply)
	}
	_ = conn.Close()
	refused := func(id, code string) {
		t.Helper()
		conn, reply := h.m.DialTunnel(t.Context(), id, 22)
		if conn != nil || reply.Code != code {
			t.Fatalf("%s: reply = %+v, want %s", id, reply, code)
		}
	}
	refused("cc-ffffffffffff", proto.ErrorComputeContainerNotRunning)
	h.mu.Lock()
	h.dialErr = errors.New("connection refused")
	h.mu.Unlock()
	refused(ccID, proto.ErrorComputeContainerPortRefused)
	// The pid is given to another process between asking and entering.
	h.mu.Lock()
	h.dialErr = nil
	h.onDial = func() { h.d.with(func() { h.d.containers[ccName].pid += 1000 }) }
	h.mu.Unlock()
	refused(ccID, proto.ErrorComputeContainerNotRunning)
	h.sync()
	refused(ccID, proto.ErrorComputeContainerNotRunning)
}

func TestTerminalAndLogsReachOnlyOwnedComputeContainers(t *testing.T) {
	h := newHarness(t)
	h.run(t)
	h.d.logText = "ready\n"
	for _, ref := range []string{ccID, ccName} {
		argv, _, err := h.m.TerminalSession(t.Context(), ref)
		if err != nil || !slices.Equal(argv[:3], []string{"docker", "exec", ccName}) || !strings.Contains(argv[len(argv)-1], "exec /bin/sh") ||
			!strings.Contains(argv[len(argv)-1], "exec /bin/bash") {
			t.Fatalf("argv = %v, %v", argv, err)
		}
	}
	var out bytes.Buffer
	if err := h.m.StreamLogs(t.Context(), ccID, false, &out); err != nil || out.String() != "ready\n" {
		t.Fatalf("logs %q, %v", out.String(), err)
	}
	if _, _, err := h.m.TerminalSession(t.Context(), "gwcc-cc-ffffffffffff"); err == nil {
		t.Fatal("a terminal into a container the manager does not own")
	}
	if err := h.m.StreamLogs(t.Context(), "cc-ffffffffffff", false, &out); err == nil {
		t.Fatal("logs of a container the manager does not own")
	}
}

func TestTheNextStepDecisions(t *testing.T) {
	spec := proto.ComputeContainer{Desired: proto.ComputeContainerDesiredRunning, Generation: 2, Binding: 2}
	stopped := spec
	stopped.Desired = proto.ComputeContainerDesiredStopped
	now := observed{generation: 2, binding: 2}
	with := func(f func(*observed)) observed { o := now; f(&o); return o }
	for name, c := range map[string]struct{ got, want action }{
		"old generation": {decideExisting(spec, with(func(o *observed) { o.generation = 1 })), actRecreate},
		"stop":           {decideExisting(stopped, with(func(o *observed) { o.running = true })), actStop},
		"stopped":        {decideExisting(stopped, now), actReportStopped},
		"rebind":         {decideExisting(spec, with(func(o *observed) { o.binding, o.running = 1, true })), actRebind},
		"restart":        {decideExisting(spec, with(func(o *observed) { o.running, o.restart = true, true })), actRestart},
		"watch":          {decideExisting(spec, with(func(o *observed) { o.running = true })), actWatch},
		"ended":          {decideExisting(spec, with(func(o *observed) { o.ran = true })), actEnded},
		"start":          {decideExisting(spec, now), actStart},
		"create":         {decideAbsent(spec, marker{}), actCreate},
		"retry":          {decideAbsent(spec, marker{Generation: 2}), actCreate},
		"recreate":       {decideAbsent(spec, marker{Generation: 1, Created: true}), actCreate},
		"lost":           {decideAbsent(spec, marker{Generation: 2, Created: true}), actLost},
		"never created":  {decideAbsent(stopped, marker{}), actReportStopped},
		"from rebind":    {decideAbsent(spec, marker{Generation: 2, Created: true, RebindImage: "i"}), actCreateFromRebind},
		"rebind stopped": {decideAbsent(stopped, marker{Generation: 2, RebindImage: "i"}), actReportStopped},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d, want %d", name, c.got, c.want)
		}
	}
}

// A candidate under another name must be tagged as the image; a runtime that
// cannot tag fails the pull rather than launching an unexpected name.
func TestACandidateThatCannotBeTaggedIsNotLaunched(t *testing.T) {
	h := newHarness(t)
	delete(h.d.images, "example/dev:1")
	spec := h.spec()
	spec.Image = "example/other:1"
	spec.ImagePullCandidates = []proto.ImagePullCandidate{{Ref: "mirror/other:1"}}
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerImagePull)
	if h.d.count("pull") == 0 || h.runCount() != 0 {
		t.Fatalf("pulls %d, runs %d", h.d.count("pull"), h.runCount())
	}
}

// Dropping a compute container and listing it again while its step is in a slow call
// never leaves two workers on one container.
func TestAComputeContainerListedAgainWaitsForItsOldWorker(t *testing.T) {
	h := newHarness(t)
	release := make(chan struct{})
	h.d.with(func() { h.d.block["run"] = release })
	spec := h.spec()
	h.apply(spec)
	eventually(t, "running the container", func() bool { return h.d.count("run") == 1 })
	h.sync()
	h.d.with(func() { delete(h.d.block, "run") })
	h.sync(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	if h.runCount() != 1 {
		t.Fatalf("runs = %d", h.runCount())
	}
}

func TestBoundDirectoriesAreKnownRunningStoppedAndAfterARestart(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	volume := h.lastRun().Mounts[0].Source
	if got := h.m.BoundDirs(true); !slices.Equal(got, []string{volume}) {
		t.Fatalf("running = %v", got)
	}
	spec.Desired = proto.ComputeContainerDesiredStopped
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerStopped, "")
	if len(h.m.BoundDirs(true)) != 0 || !slices.Equal(h.m.BoundDirs(false), []string{volume}) {
		t.Fatalf("stopped = %v %v", h.m.BoundDirs(true), h.m.BoundDirs(false))
	}
	spec.Desired = proto.ComputeContainerDesiredRunning
	h.apply(spec)
	h.rec.wait(t, "running", func(st proto.ComputeContainerStatus) bool { return st.State == proto.ComputeContainerRunning })
	h.restart()
	h.d.with(func() { h.d.block["status"] = make(chan struct{}) })
	h.sync(spec)
	// Before the first look at the container.
	if got := h.m.BoundDirs(true); !slices.Equal(got, []string{volume}) {
		t.Fatalf("after a restart = %v", got)
	}
}
