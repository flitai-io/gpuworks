package app

import (
	"log/slog"
	"path/filepath"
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
	// report sends one app status to the server, reportJob one job run's.
	report    func(proto.AppStatus)
	reportJob func(proto.AppJobRunStatus)
	// reportWorkspace sends one workspace status to the server.
	reportWorkspace func(proto.AppWorkspaceStatus)
	// grantDevices gives a job run's container its cards (the engine's
	// device injection); nil runs no job runs.
	grantDevices func(ws *runtime.WorkloadSpec, indexes []int) error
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
		Owner:            appOwner(w.stateDir),
		SandboxSupported: func() (bool, string) { return appSandboxSupported(w.runtimeName()) },
		GrantDevices:     w.grantDevices,
		ReportJob:        w.reportJob,
		ReportWorkspace:  w.reportWorkspace,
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

// appOwner is what tells this agent's app and job run containers from those
// of another agent on the same container runtime: its state directory as an
// absolute path, the value the engine labels its own containers with
// (engine.WorkloadOwner.StateDir).
func appOwner(stateDir string) string {
	if stateDir == "" {
		return ""
	}
	if abs, err := filepath.Abs(stateDir); err == nil {
		return abs
	}
	return stateDir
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

// appJobStatusReporter is the one path a job run's status takes to the
// server: a state change or a failure code at once, pull progress at most
// once a second; a final state releases the gate's entry for the run.
func appJobStatusReporter(gate *progressGate, emit func(t string, d any)) func(proto.AppJobRunStatus) {
	return func(st proto.AppJobRunStatus) {
		gate.report("job\x00"+st.ID, st.State+"\x00"+st.Code, proto.AppJobRunFinal(st.State), func() {
			emit(proto.TStatusAppJob, st)
		})
	}
}

// appWorkspaceStatusReporter is the one path a workspace's status takes to
// the server: anything but pull progress at once (the worker reports a
// state only when it changes, and CPU and memory once a minute), pull
// progress at most once a second.
func appWorkspaceStatusReporter(gate *progressGate, emit func(t string, d any)) func(proto.AppWorkspaceStatus) {
	return func(st proto.AppWorkspaceStatus) {
		gate.report("workspace\x00"+st.ID, st.State+"\x00"+st.Code, st.State != proto.WorkspacePulling, func() {
			emit(proto.TStatusAppWorkspace, st)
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
