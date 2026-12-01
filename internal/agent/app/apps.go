package app

import (
	"log/slog"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/agent/conn"
	"gpuworks.ai/gpuworks/internal/agent/imagepull"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/agent/sandboxapi"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

// appWiring is what the node lends the runner of its app instances: narrow
// functions and values, never the node itself. The composition root fills it
// from the node and holds the runner beside the node, not in it: package
// apps owns every piece of app state and its locks, and the server
// connection reaches the runner through conn.Apps.
type appWiring struct {
	log *slog.Logger
	// hasRuntime: the node has a container runtime at all. simulated: it is
	// a simulated node, whose app containers would run on the real host.
	hasRuntime, simulated bool
	driver                func() runtime.Driver
	runtimeName           func() string
	puller                *imagepull.Puller
	network               func() proto.NetworkConfig
	storageRoot           func(storageID uint) (storagefiles.Root, error)
	storageDo             func(storageID uint, op string, timeout time.Duration, fn func() error) error
	stateDir              string
	// report sends one app status to the server.
	report func(proto.AppStatus)
}

// newAppManager builds the runner of the node's app instances, or nil (the
// node then offers no apps) without a container runtime or on a simulated
// node.
func newAppManager(w appWiring) *apps.Manager {
	if !w.hasRuntime || w.simulated {
		return nil
	}
	cfg := apps.Config{
		Log:              w.log,
		Driver:           w.driver,
		Report:           w.report,
		Network:          w.network,
		StorageRoot:      w.storageRoot,
		StorageDo:        w.storageDo,
		StateDir:         w.stateDir,
		SandboxSupported: func() (bool, string) { return appSandboxSupported(w.runtimeName()) },
	}
	if w.puller != nil {
		// A nil *imagepull.Puller must not become a non-nil interface: the
		// runner then makes a private puller.
		cfg.Puller = w.puller
	}
	if ok, _ := appSandboxSupported(w.runtimeName()); ok {
		sock, _ := docker.LocalSocket()
		cfg.Sandbox = sandboxapi.New(w.stateDir, sock, apps.SandboxPuller{Puller: cfg.Puller, Driver: w.driver}, w.log)
	}
	return apps.New(cfg)
}

// withApps makes c serve the node's app instances, when it has any.
func withApps(c *conn.Conn, m *apps.Manager) *conn.Conn {
	if m == nil {
		return c
	}
	return c.WithApps(m)
}

func closeAppManager(m *apps.Manager) {
	if m != nil {
		m.Close()
	}
}

// appStatusReporter is the one path an app status takes to the server. As for
// instances, a state change or a failure code goes out at once and pull
// progress at most once a second (gate); running, failed and stopped release
// the gate's entry for the instance.
func appStatusReporter(gate *progressGate, emit func(t string, d any)) func(proto.AppStatus) {
	return func(st proto.AppStatus) {
		terminal := st.State == proto.AppRunning || st.State == proto.AppFailed || st.State == proto.AppStopped
		gate.report("app\x00"+st.ID, st.State+"\x00"+st.Code, terminal, func() {
			emit(proto.TStatusApp, st)
		})
	}
}

// appSandboxSupported says whether the sandbox endpoint can run under the
// named runtime: it speaks the Docker API to the node's daemon, so it needs
// docker with a local socket.
func appSandboxSupported(runtimeName string) (bool, string) {
	if runtimeName != runtime.DriverDocker {
		return false, "runtime " + runtimeName + " has no Docker API"
	}
	if _, ok := docker.LocalSocket(); !ok {
		return false, "the Docker daemon socket is not local"
	}
	return true, ""
}
