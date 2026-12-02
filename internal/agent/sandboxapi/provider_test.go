package sandboxapi

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestSocketDirectoryAndPermissions(t *testing.T) {
	h := newHarness(t)
	dir, err := h.p.Start(appA, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o755 || !info.IsDir() {
		t.Fatalf("dir %s: %v %v", dir, info.Mode(), err)
	}
	sock, err := os.Stat(filepath.Join(dir, SocketName))
	if err != nil || sock.Mode()&os.ModeSocket == 0 || sock.Mode().Perm() != 0o666 {
		t.Fatalf("socket: %v %v", sock.Mode(), err)
	}
	// Starting again only replaces the limits.
	again, err := h.p.Start(appA, &proto.SandboxLimits{MaxContainers: 1})
	if err != nil || again != dir {
		t.Fatalf("restart running = %q %v", again, err)
	}
	if got := h.p.endpoints[appA].currentLimits().MaxContainers; got != 1 {
		t.Fatalf("limits not replaced: %d", got)
	}
}

func TestStartRefusesBadInputs(t *testing.T) {
	h := newHarness(t)
	for _, id := range []string{"", "../x", "app/x", "APP-1", strings.Repeat("a", 65)} {
		if _, err := h.p.Start(id, nil); err == nil {
			t.Fatalf("Start(%q) accepted", id)
		}
		if err := h.p.Stop(id); err == nil {
			t.Fatalf("Stop(%q) accepted", id)
		}
	}
	noDaemon := New(h.state, "", nil, nil)
	if _, err := noDaemon.Start(appA, nil); err == nil {
		t.Fatalf("Start without a daemon socket accepted")
	}
	if err := noDaemon.Stop(appA); err != nil {
		t.Fatalf("Stop without a daemon socket: %v", err)
	}
	// Something that is not a socket where the socket goes is left alone.
	dir := filepath.Join(h.state, "sandbox", appB)
	if err := os.MkdirAll(filepath.Join(dir, SocketName), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.p.Start(appB, nil); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Fatalf("Start over a directory = %v", err)
	}
}

func TestEndpointRestartsInTheSameDirectory(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	c.mustCall(http.MethodGet, "/_ping", nil, 200)
	// An app container holds the directory open, as a bind mount would.
	dir := filepath.Dir(c.socket)
	held, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := h.p.Stop(appA); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.socket); !os.IsNotExist(err) {
		t.Fatalf("socket left after Stop: %v", err)
	}
	if _, err := net.Dial("unix", c.socket); err == nil {
		t.Fatalf("stopped endpoint still answers")
	}
	h.start(appA, nil)
	c.http.CloseIdleConnections()
	c.mustCall(http.MethodGet, "/_ping", nil, 200)

	// A crashed agent leaves its socket file behind; the next start takes
	// the same path over.
	if err := h.p.Stop(appA); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", c.socket)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	if _, err := os.Stat(c.socket); err != nil {
		t.Fatalf("stale socket not left: %v", err)
	}
	h.start(appA, nil)
	c.http.CloseIdleConnections()
	c.mustCall(http.MethodGet, "/_ping", nil, 200)
	info, _ := os.Stat(dir)
	heldInfo, _ := held.Stat()
	if !os.SameFile(info, heldInfo) {
		t.Fatalf("directory was replaced; a bound container would lose the socket")
	}
}

func TestStopRemovesEveryContainerOfTheInstanceOnly(t *testing.T) {
	h := newHarness(t)
	a := h.start(appA, nil)
	b := h.start(appB, nil)
	runningContainer(a)
	a.create("", nil)
	keep := b.create("", nil)
	plain := h.docker.addContainer("gpuworks-qwen", nil, true)
	if err := h.p.Stop(appA); err != nil {
		t.Fatal(err)
	}
	h.docker.mu.Lock()
	var left []string
	for id := range h.docker.containers {
		left = append(left, id)
	}
	h.docker.mu.Unlock()
	if len(left) != 2 || !containsAll(left, keep, plain.ID) {
		t.Fatalf("after Stop: %v", left)
	}
	if !h.docker.called("force=1&v=1") {
		t.Fatalf("containers not force-removed with volumes: %v", h.docker.callLog())
	}
	if st := h.p.Status(appA); st.Available || st.Reason == "" {
		t.Fatalf("stopped status = %+v", st)
	}
	// Stopping an instance that never started still clears its containers.
	h.docker.addContainer("sandbox-left", map[string]string{proto.SandboxLabel: "app-cccccccccccc"}, false)
	if err := h.p.Stop("app-cccccccccccc"); err != nil {
		t.Fatal(err)
	}
	if h.docker.containerCount() != 2 {
		t.Fatalf("never-started instance's container kept")
	}
	h.docker.mu.Lock()
	h.docker.down = true
	h.docker.mu.Unlock()
	if err := h.p.Stop(appB); err == nil {
		t.Fatalf("Stop hid a daemon failure")
	}
}

func containsAll(list []string, want ...string) bool {
	set := map[string]bool{}
	for _, s := range list {
		set[s] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}

func TestReclaimRemovesOnlyUnwantedInstances(t *testing.T) {
	h := newHarness(t)
	h.start(appA, nil) // running here: never reclaimed
	kept := h.docker.addContainer("k", map[string]string{proto.SandboxLabel: "app-keep00000000"}, true)
	gone := h.docker.addContainer("g", map[string]string{proto.SandboxLabel: "app-gone00000000"}, true)
	mine := h.docker.addContainer("m", map[string]string{proto.SandboxLabel: appA}, true)
	plain := h.docker.addContainer("gwapp-app-gone00000000", nil, true)
	for _, d := range []string{"app-keep00000000", "app-gone00000000"} {
		if err := os.MkdirAll(filepath.Join(h.state, "sandbox", d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.p.Reclaim(context.Background(), map[string]bool{"app-keep00000000": true}); err != nil {
		t.Fatal(err)
	}
	h.docker.mu.Lock()
	_, hasKept := h.docker.containers[kept.ID]
	_, hasGone := h.docker.containers[gone.ID]
	_, hasMine := h.docker.containers[mine.ID]
	_, hasPlain := h.docker.containers[plain.ID]
	h.docker.mu.Unlock()
	if !hasKept || hasGone || !hasMine || !hasPlain {
		t.Fatalf("reclaim: kept=%t gone=%t mine=%t plain=%t", hasKept, hasGone, hasMine, hasPlain)
	}
	for d, want := range map[string]bool{"app-keep00000000": true, "app-gone00000000": false, appA: true} {
		_, err := os.Stat(filepath.Join(h.state, "sandbox", d))
		if (err == nil) != want {
			t.Fatalf("dir %s present=%t want %t", d, err == nil, want)
		}
	}
	// No sandbox directory yet is not an error.
	empty := New(t.TempDir(), h.docker.socket, nil, nil)
	if err := empty.Reclaim(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	h.docker.mu.Lock()
	h.docker.down = true
	h.docker.mu.Unlock()
	if err := h.p.Reclaim(context.Background(), nil); err == nil {
		t.Fatalf("Reclaim hid a daemon failure")
	}
}

// Another agent sharing the daemon holds instances this one does not know:
// the sandboxes labelled with its state directory are not reclaimed here,
// while unlabelled ones (made before the label) still are. Every sandbox
// this agent creates carries its own state directory, whatever the app
// asked for.
func TestReclaimLeavesAnotherAgentsSandboxes(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	c.create("", map[string]any{"Image": "python:3.11-slim", "Labels": map[string]any{runtime.LabelStateDir: "/elsewhere"}})
	labels, _ := h.docker.lastCreate()["Labels"].(map[string]any)
	if labels[runtime.LabelStateDir] != h.state || labels[proto.SandboxLabel] != appA {
		t.Fatalf("created labels = %v", labels)
	}
	other := h.docker.addContainer("o", map[string]string{proto.SandboxLabel: "app-other0000000", runtime.LabelStateDir: "/var/lib/other-agent"}, true)
	own := h.docker.addContainer("w", map[string]string{proto.SandboxLabel: "app-gone00000000", runtime.LabelStateDir: h.state}, true)
	old := h.docker.addContainer("u", map[string]string{proto.SandboxLabel: "app-old000000000"}, true)
	if err := h.p.Reclaim(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	h.docker.mu.Lock()
	_, hasOther := h.docker.containers[other.ID]
	_, hasOwn := h.docker.containers[own.ID]
	_, hasOld := h.docker.containers[old.ID]
	h.docker.mu.Unlock()
	if !hasOther || hasOwn || hasOld {
		t.Fatalf("reclaim: other agent's=%t own stale=%t unlabelled=%t", hasOther, hasOwn, hasOld)
	}
}

func TestStatusReportsContainersAndMemoryWithoutWaiting(t *testing.T) {
	h := newHarness(t)
	clock := time.Unix(1_800_000_000, 0)
	now = func() time.Time { return clock }
	t.Cleanup(func() { now = time.Now })
	c := h.start(appA, nil)

	st := h.p.Status(appA)
	if !st.Available || st.Containers != 0 {
		t.Fatalf("fresh status = %+v", st)
	}
	runningContainer(c) // invalidates the cache
	c.create("", nil)   // created, not running: counted, no stats
	eventually(t, "refresh after create", func() bool {
		st = h.p.Status(appA)
		return st.Containers == 2
	})
	if st.MemoryBytes != 100<<20 {
		t.Fatalf("memory = %d, want usage less inactive_file", st.MemoryBytes)
	}
	// Within the TTL the daemon is not asked again.
	before := len(h.docker.callLog())
	for i := 0; i < 50; i++ {
		h.p.Status(appA)
	}
	time.Sleep(20 * time.Millisecond)
	if got := h.docker.callLog()[before:]; len(got) != 0 {
		t.Fatalf("status within TTL hit the daemon: %v", got)
	}
	// Past the TTL with the daemon failing: unavailable, last counts kept.
	h.docker.mu.Lock()
	h.docker.down = true
	h.docker.mu.Unlock()
	clock = clock.Add(statusTTL)
	h.p.Status(appA)
	eventually(t, "failed refresh", func() bool {
		st = h.p.Status(appA)
		return !st.Available
	})
	if st.Containers != 2 || !strings.Contains(st.Reason, "docker daemon unavailable") {
		t.Fatalf("daemon down status = %+v", st)
	}
}
