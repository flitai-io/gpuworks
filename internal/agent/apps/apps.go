// Package apps runs app instances on a node: long-running containers for
// tools the platform does not build itself. The server hands the node each
// instance complete (proto.AppDesiredState); this package pulls its image,
// binds its storage directories, runs it in the host network, probes it,
// keeps it alive, serves its node-local gateway endpoint and reports
// proto.AppStatus. It knows nothing about any one app.
//
// The Manager owns every piece of app state on the node and the locks that
// guard it; the agent's composition root holds the Manager and hands it what
// it needs as narrow functions (Config), and the server connection reaches it
// through its own interface. Nothing of it lives on the node runtime.
//
// Every instance has a worker goroutine of its own, so the work on one
// instance is serialized while instances proceed independently. App
// containers are named proto.AppContainerPrefix + ID: they are never taken
// for inference instances ("gpuworks-") and the other way round.
package apps

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/imagepull"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Container labels of an app container. The instance label must not be
// proto.SandboxLabel: the sandbox endpoint treats every container carrying
// that label with the instance's ID as one the app created, so the app could
// list, inspect, exec into and remove its own container through it, and the
// container would count against its sandbox quota and status.
const (
	LabelInstance   = "ai.gpuworks.app-id"
	LabelGeneration = "ai.gpuworks.app-generation"
	LabelApp        = "ai.gpuworks.app"
)

// ValidID reports whether id is a well-formed app instance ID
// (proto.ValidAppID). Anything else is refused: the ID names a container and
// a file in the state directory.
func ValidID(id string) bool { return proto.ValidAppID(id) }

// ContainerName is the container of an app instance.
func ContainerName(id string) string { return proto.AppContainerPrefix + id }

// SandboxProvider gives an app instance its restricted Docker API endpoint
// (sandboxapi.Provider has this shape). Start returns the host directory
// holding the endpoint's socket, which is bound to proto.SandboxSocketDir in
// the container; it may be called again for an instance whose endpoint
// already runs (a recreated or adopted container). Stop removes the endpoint
// and the instance's sandbox containers. Reclaim removes the sandbox
// containers and endpoints of every instance not in keep.
type SandboxProvider interface {
	Start(id string, limits *proto.SandboxLimits) (hostDir string, err error)
	Stop(id string) error
	Status(id string) proto.AppSandboxStatus
	Reclaim(ctx context.Context, keep map[string]bool) error
}

// Opener opens one gateway stream to the server for an app instance
// ((*conn.Conn).OpenGatewayStream of the live connection).
type Opener = func(ctx context.Context, appID string) (net.Conn, error)

// Config wires a Manager to the node.
type Config struct {
	Log *slog.Logger
	// Driver is the node's current container runtime (it can change).
	Driver func() runtime.Driver
	// Puller pulls images from their candidate sources (the node's one
	// *imagepull.Puller, shared with the engine). Nil makes a private one.
	Puller ImagePuller
	// Report sends one status to the server; the caller bounds progress.
	Report func(proto.AppStatus)
	// Network is the node's effective network configuration (its proxy).
	Network func() proto.NetworkConfig
	// StorageRoot resolves a storage on this node.
	StorageRoot func(storageID uint) (storagefiles.Root, error)
	// StorageDo runs a filesystem call under a storage with a time limit
	// (the mount manager's guard against a hung NFS); nil runs it directly.
	StorageDo func(storageID uint, op string, timeout time.Duration, fn func() error) error
	// StateDir holds the generation marker of each container (for runtimes
	// whose containers carry no labels). Empty keeps none.
	StateDir string
	// Owner tells this agent apart from the other agents that may share its
	// container runtime: its state directory as an absolute path, labelled
	// on every container the Manager makes (runtime.LabelStateDir). The
	// orphan sweeps leave a container labelled with another owner alone; a
	// container with no such label (made before it, or on a runtime that
	// keeps no labels) is judged by its name alone. Empty labels none.
	Owner string
	// Sandbox serves sandbox endpoints; nil means this agent offers none.
	Sandbox SandboxProvider
	// SandboxSupported says whether the node can offer a sandbox endpoint
	// now (docker with a local socket) and why not. Nil means it can.
	SandboxSupported func() (bool, string)
	// Timezone is the node's time zone name, given to a container whose
	// environment sets no TZ; "" gives none. Nil reads the host's
	// (HostTimezone).
	Timezone func() string
	// GrantDevices gives a job run's container its cards through the node's
	// device injection (the engine's GrantDevices). Nil: this agent runs no
	// job runs (it does not advertise proto.CapAppJobs).
	GrantDevices func(ws *runtime.WorkloadSpec, indexes []int) error
	// ReportJob sends one job run status to the server.
	ReportJob func(proto.AppJobRunStatus)
	// DevicePathExists reports whether a device path exists on this host;
	// a job's --device option whose path does not is left out
	// (dropMissingDevices). Nil checks the host's filesystem.
	DevicePathExists func(path string) bool
	// ReportWorkspace sends one workspace status to the server; nil: this
	// agent runs no workspaces (it does not advertise
	// proto.CapAppWorkspaces).
	ReportWorkspace func(proto.AppWorkspaceStatus)

	// Timings; zero selects the defaults below.
	LivenessInterval time.Duration // how often a running container is checked
	HealthTimeout    time.Duration // how long a new container may take to pass its probe
	HealthInterval   time.Duration // between two probes
	BackoffBase      time.Duration // first wait after a failure
	BackoffMax       time.Duration // longest wait after repeated failures
	StableAfter      time.Duration // running this long forgives earlier failures
	GatewayWait      time.Duration // how long a gateway connection waits for a server link
	JobPoll          time.Duration // how often a job run's container is looked at
	// JobCancelGrace overrides the grace a run names between SIGTERM and
	// SIGKILL (tests); zero keeps the run's.
	JobCancelGrace time.Duration
}

// Defaults of Config's timings.
const (
	DefaultLivenessInterval = 15 * time.Second
	DefaultHealthTimeout    = 10 * time.Minute
	DefaultHealthInterval   = 2 * time.Second
	DefaultBackoffBase      = 10 * time.Second
	DefaultBackoffMax       = 5 * time.Minute
	DefaultStableAfter      = 5 * time.Minute
	DefaultGatewayWait      = 5 * time.Second
	DefaultJobPoll          = 2 * time.Second
)

// Manager runs the node's app instances.
type Manager struct {
	cfg    Config
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	link   gatewayLink

	mu      sync.Mutex
	workers map[string]*worker
	closed  bool

	// reclaiming is set while a sandbox reclaim runs (reclaimInBackground).
	reclaiming atomic.Bool

	// jobs are the node's job runs, with their own lock (jobs.go).
	jobs jobSet

	// workspaces are the node's workspaces, with their own lock
	// (workspaces.go).
	workspaces workspaceSet
}

// New returns a Manager; Close stops its workers.
func New(cfg Config) *Manager {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Report == nil {
		cfg.Report = func(proto.AppStatus) {}
	}
	if cfg.ReportJob == nil {
		cfg.ReportJob = func(proto.AppJobRunStatus) {}
	}
	if cfg.Network == nil {
		cfg.Network = func() proto.NetworkConfig { return proto.NetworkConfig{} }
	}
	if cfg.Timezone == nil {
		cfg.Timezone = HostTimezone
	}
	if cfg.DevicePathExists == nil {
		cfg.DevicePathExists = hostPathExists
	}
	if cfg.Puller == nil {
		cfg.Puller = imagepull.New(imagepull.Config{Log: cfg.Log, Network: cfg.Network})
	}
	defaults := []struct {
		v *time.Duration
		d time.Duration
	}{
		{&cfg.LivenessInterval, DefaultLivenessInterval}, {&cfg.HealthTimeout, DefaultHealthTimeout},
		{&cfg.HealthInterval, DefaultHealthInterval}, {&cfg.BackoffBase, DefaultBackoffBase},
		{&cfg.BackoffMax, DefaultBackoffMax}, {&cfg.StableAfter, DefaultStableAfter},
		{&cfg.GatewayWait, DefaultGatewayWait}, {&cfg.JobPoll, DefaultJobPoll},
	}
	for _, d := range defaults {
		if *d.v <= 0 {
			*d.v = d.d
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{cfg: cfg, log: cfg.Log, ctx: ctx, cancel: cancel, workers: map[string]*worker{}, jobs: jobSet{workers: map[string]*jobWorker{}},
		workspaces: workspaceSet{workers: map[string]*workspaceWorker{}}}
}

// Close stops every worker and gateway endpoint. Containers keep running: a
// restarted agent adopts them.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.cancel()
	m.wg.Wait()
}

// SetDesiredFull applies a full desired state: every listed instance is
// brought to its desired state, every other one this agent holds is removed,
// and every worker reports its current status again (the server re-syncs on
// a new connection and may have missed the last report).
func (m *Manager) SetDesiredFull(specs []proto.AppDesiredState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	keep := map[string]bool{}
	for _, spec := range specs {
		if !ValidID(spec.ID) {
			m.log.Warn("app instance with an invalid id ignored", "id", spec.ID)
			continue
		}
		keep[spec.ID] = true
		m.upsertLocked(spec)
	}
	for id, w := range m.workers {
		if !keep[id] {
			m.removeLocked(id)
		}
		w.resend = true
		w.wake()
	}
}

// ApplyUpdate applies an incremental update. An ID removed that this agent
// never held is removed all the same, in case its container outlived the
// desired state.
func (m *Manager) ApplyUpdate(specs []proto.AppDesiredState, removed []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, spec := range specs {
		if !ValidID(spec.ID) {
			m.log.Warn("app instance with an invalid id ignored", "id", spec.ID)
			continue
		}
		m.upsertLocked(spec)
	}
	for _, id := range removed {
		if !ValidID(id) {
			m.log.Warn("removal of an app instance with an invalid id ignored", "id", id)
			continue
		}
		m.removeLocked(id)
	}
}

func (m *Manager) upsertLocked(spec proto.AppDesiredState) {
	if m.closed {
		return
	}
	w := m.workers[spec.ID]
	if w == nil {
		w = m.startWorkerLocked(spec.ID)
	}
	changed := !w.known || w.removed || w.spec.Generation != spec.Generation || w.spec.Running != spec.Running
	w.spec, w.known, w.removed = spec, true, false
	if changed {
		// A new generation or a stop supersedes whatever the worker is
		// doing (a pull of the old image, a health wait) and earlier
		// failures no longer count.
		w.fresh = true
		if w.cancelAttempt != nil {
			w.cancelAttempt()
		}
	}
	w.wake()
}

func (m *Manager) removeLocked(id string) {
	if m.closed {
		return
	}
	w := m.workers[id]
	if w == nil {
		w = m.startWorkerLocked(id)
	}
	if w.removed {
		return
	}
	w.removed = true
	if w.cancelAttempt != nil {
		w.cancelAttempt()
	}
	w.wake()
}

func (m *Manager) startWorkerLocked(id string) *worker {
	w := &worker{m: m, id: id, kick: make(chan struct{}, 1)}
	m.workers[id] = w
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		w.run()
	}()
	return w
}

// forget drops a worker whose instance was removed, unless it was added again
// meanwhile; it reports whether the worker is done.
func (m *Manager) forget(w *worker) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !w.removed {
		return false
	}
	if m.workers[w.id] == w {
		delete(m.workers, w.id)
	}
	return true
}

// IDs are the app instances this agent holds (removals in progress included).
func (m *Manager) IDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.workers))
	for id := range m.workers {
		out = append(out, id)
	}
	return out
}

// CleanupOrphans removes app containers ("gwapp-") of instances this agent
// does not hold. Like the instance sweep it runs only when the server enables
// orphan cleanup (DesiredState.OrphanCleanup), after SetDesiredFull: name
// ownership is not cluster-scoped. A container labelled with another agent's
// owner (Config.Owner) is left alone. Instance containers are never touched.
func (m *Manager) CleanupOrphans(ctx context.Context) error {
	driver := m.driver()
	if driver == nil {
		return errors.New("no container runtime is configured")
	}
	names, err := driver.ListContainers(ctx)
	if err != nil {
		return fmt.Errorf("list containers for app orphan cleanup: %w", err)
	}
	m.mu.Lock()
	keep := map[string]bool{}
	for id := range m.workers {
		keep[ContainerName(id)] = true
	}
	m.mu.Unlock()
	var failures []string
	for _, name := range names {
		if !strings.HasPrefix(name, proto.AppContainerPrefix) || keep[name] {
			continue
		}
		other, err := m.ownedByAnother(ctx, driver, name)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		if other {
			continue
		}
		m.log.Info("removing orphan app container", "name", name)
		if err := driver.Stop(ctx, name); err != nil {
			// Remove is forced; a failed stop only loses the graceful exit.
			m.log.Warn("orphan app container stop failed", "name", name, "err", err)
		}
		if err := driver.Remove(ctx, name); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		id := strings.TrimPrefix(name, proto.AppContainerPrefix)
		if ValidID(id) {
			m.stopSandbox(id)
			m.dropMarker(id)
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("app orphan cleanup failed for %d container(s): %s", len(failures), strings.Join(failures, "; "))
	}
	return nil
}

// ownedByAnother reports whether container name is labelled as made by an
// agent other than this one (Config.Owner). On a runtime that reports no
// labels nothing is: the container is judged by its name. A container gone
// meanwhile is not another's (removing it is a no-op).
func (m *Manager) ownedByAnother(ctx context.Context, driver runtime.Driver, name string) (bool, error) {
	inspector, ok := driver.(runtime.WorkloadInspector)
	if !ok {
		return false, nil
	}
	inspected, err := inspector.InspectWorkload(ctx, name)
	if err != nil {
		if st, serr := driver.Status(ctx, name); serr == nil && !st.Exists {
			return false, nil
		}
		return false, fmt.Errorf("inspect owner: %w", err)
	}
	owner := inspected.Labels[runtime.LabelStateDir]
	return owner != "" && owner != m.cfg.Owner, nil
}

// ownerLabel labels a container this Manager makes with its owner.
func (m *Manager) ownerLabel(labels map[string]string) {
	if m.cfg.Owner != "" {
		labels[runtime.LabelStateDir] = m.cfg.Owner
	}
}

func (m *Manager) driver() runtime.Driver {
	if m.cfg.Driver == nil {
		return nil
	}
	return m.cfg.Driver()
}

// sandboxSupport says whether this node can give an app a sandbox endpoint.
func (m *Manager) sandboxSupport() (bool, string) {
	if m.cfg.Sandbox == nil {
		return false, "this agent has no sandbox endpoint"
	}
	if m.cfg.SandboxSupported != nil {
		return m.cfg.SandboxSupported()
	}
	return true, ""
}

func (m *Manager) stopSandbox(id string) {
	if m.cfg.Sandbox == nil {
		return
	}
	if err := m.cfg.Sandbox.Stop(id); err != nil {
		m.log.Warn("app sandbox endpoint cleanup failed", "app_instance", id, "err", err)
	}
}
