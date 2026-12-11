package app

import (
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/proto"
)

// dockerNamedDriver is a container runtime that calls itself docker.
type dockerNamedDriver struct{ imagePullTestDriver }

func (d *dockerNamedDriver) Name() string { return "docker" }

func newAppsTestNode(t *testing.T) *NodeRuntime {
	t.Helper()
	return newNodeRuntime(slog.New(slog.NewTextHandler(io.Discard, nil)), &dockerNamedDriver{}, t.TempDir(), "", metricsOnlyProber{}, nil)
}

// appWiringOf lends the runner what Agent.Run lends it from n.
func appWiringOf(n *NodeRuntime, simulated bool) appWiring {
	return appWiring{
		log: n.log, hasRuntime: n.engine != nil, simulated: simulated,
		driver: n.runtimeDriver, runtimeName: n.RuntimeDriverName, puller: n.puller,
		network: n.network, storageRoot: n.storageWork().filesRoot, storageDo: n.storageDo,
		stateDir: n.stateDir, report: appStatusReporter(n.progress, n.emit),
	}
}

// sentAppStatuses collects every status.app a bound node sends.
type sentAppStatuses struct {
	mu  sync.Mutex
	all []proto.AppStatus
}

func (s *sentAppStatuses) send(t string, d any) error {
	if t != proto.TStatusApp {
		return nil
	}
	raw, _ := json.Marshal(d)
	var st proto.AppStatus
	_ = json.Unmarshal(raw, &st)
	s.mu.Lock()
	s.all = append(s.all, st)
	s.mu.Unlock()
	return nil
}

func (s *sentAppStatuses) wait(t *testing.T, match func(proto.AppStatus) bool) proto.AppStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for _, st := range s.all {
			if match(st) {
				s.mu.Unlock()
				return st
			}
		}
		s.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("no matching status.app; got %+v", s.all)
	return proto.AppStatus{}
}

// The app runner is wired to the node's storages and reports through the
// node's connection as status.app.
func TestAppStatusReachesTheServerThroughTheNode(t *testing.T) {
	n := newAppsTestNode(t)
	m := newAppManager(appWiringOf(n, false))
	if m == nil {
		t.Fatal("no app runner on a node with a container runtime")
	}
	defer m.Close()
	sent := &sentAppStatuses{}
	n.Bind(sent.send)
	defer n.Unbind()
	spec := proto.AppDesiredState{
		ID: "app-0123456789ab", App: "evalscope", Running: true, Generation: 1, Image: "gpuworks/evalscope:1",
		Mounts: []proto.AppMount{{StorageID: 7, Rel: ".gpuworks/apps/evalscope", Target: "/data/app"}},
	}
	m.ApplySync(t.Context(), []proto.AppDesiredState{spec}, false)
	failed := sent.wait(t, func(st proto.AppStatus) bool { return st.State == proto.AppFailed })
	// The node does not hold storage 7: the mount is refused by code.
	if failed.ID != spec.ID || failed.Code != proto.ErrorAppMount || !strings.Contains(failed.Message, "storage 7") {
		t.Fatalf("status = %+v", failed)
	}
	m.ApplyUpdate(nil, []string{spec.ID})
	sent.wait(t, func(st proto.AppStatus) bool { return st.State == proto.AppStopped && st.ID == spec.ID })
}

// No runtime, or a simulated node (whose containers would run on the real
// host): no app runner, so no apps are offered.
func TestNoAppRunnerWithoutARuntimeOrOnASimulatedNode(t *testing.T) {
	bare := newNodeRuntime(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, t.TempDir(), "none", metricsOnlyProber{}, nil)
	if m := newAppManager(appWiringOf(bare, false)); m != nil {
		m.Close()
		t.Fatal("an app runner without a container runtime")
	}
	if m := newAppManager(appWiringOf(newAppsTestNode(t), true)); m != nil {
		m.Close()
		t.Fatal("an app runner on a simulated node")
	}
	// Closing and wiring a missing runner are no-ops.
	closeAppManager(nil)
	if c := withApps(nil, nil); c != nil {
		t.Fatal("withApps changed the connection")
	}
}

func TestAppSandboxNeedsLocalDocker(t *testing.T) {
	if ok, reason := appSandboxSupported("nerdctl"); ok || reason != "runtime nerdctl has no Docker API" {
		t.Fatalf("nerdctl = %t, %q", ok, reason)
	}
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "tcp://10.0.0.1:2375")
	if ok, reason := appSandboxSupported("docker"); ok || reason != "the Docker daemon socket is not local" {
		t.Fatalf("remote docker = %t, %q", ok, reason)
	}
	sock := unansweringDockerSocket(t)
	t.Setenv("DOCKER_HOST", "unix://"+sock)
	if ok, reason := appSandboxSupported("docker"); !ok || reason != "" {
		t.Fatalf("local docker = %t, %q", ok, reason)
	}
}

// unansweringDockerSocket is a Docker socket that accepts connections and
// never answers, like a hung daemon.
func unansweringDockerSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "gwsbx") // short: a unix socket path is bounded
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return sock
}

// A Docker daemon that accepts connections but never answers must not hold up
// a state sync, nor the agent's shutdown: the sandbox reclaim speaks to its
// socket directly and runs beside the sync.
func TestStateSyncDoesNotWaitOnAnUnansweringDaemon(t *testing.T) {
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "unix://"+unansweringDockerSocket(t))
	n := newAppsTestNode(t)
	m := newAppManager(appWiringOf(n, false))
	if m == nil {
		t.Fatal("no app runner")
	}
	if caps := m.Capabilities(); len(caps) != 2 || caps[1] != proto.CapAppsSandbox {
		t.Fatalf("a docker node with a local socket offers %v", caps)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.ApplySync(t.Context(), nil, true)
		m.ApplySync(t.Context(), nil, true)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the state sync waits on the sandbox reclaim of an unanswering daemon")
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		m.Close()
	}()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("closing the app runner waits on the unanswering daemon")
	}
}

// The node runtime holds nothing of apps: the runner lives beside it.
func TestNodeRuntimeHoldsNoAppState(t *testing.T) {
	ty := reflect.TypeOf(NodeRuntime{})
	for i := 0; i < ty.NumField(); i++ {
		f := ty.Field(i)
		if f.Type.PkgPath() == reflect.TypeOf(apps.Manager{}).PkgPath() ||
			(f.Type.Kind() == reflect.Pointer && f.Type.Elem().PkgPath() == reflect.TypeOf(apps.Manager{}).PkgPath()) {
			t.Errorf("NodeRuntime.%s is app state", f.Name)
		}
	}
}
