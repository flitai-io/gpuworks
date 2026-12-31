// Package computecontainers runs the node's compute containers ("compute
// containers", ADR 0173): long-lived containers a user creates. The server
// hands the node each compute container complete (proto.ComputeContainer). A
// compute container's container is created once per generation and then only
// started and stopped, so its writable layer - the user's files - survives a
// stop; an existing one is adopted after an agent restart, one that went
// missing after it was created is a failure (proto.ErrorComputeContainerLost),
// and a container no desired state names is left alone. When a body's Binding
// differs from the container's, the stopped container is committed to a
// node-local image and created again from it with the new cards.
//
// The Manager owns every piece of compute container state on the node and its locks.
// Each compute container has a worker goroutine of its own; one more keeps the packet
// filter and one measures disk use. The composition root holds the Manager
// and hands it what it needs through Config; the server connection reaches it
// through its own interface.
package computecontainers

import (
	"context"
	"log/slog"
	"net"
	"reflect"
	"sort"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/ccnet"
	"gpuworks.ai/gpuworks/internal/agent/imagepull"
	"gpuworks.ai/gpuworks/internal/agent/lxcfs"
	"gpuworks.ai/gpuworks/internal/agent/netnsdial"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/agent/volumedisk"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Container labels of a compute container's container.
const (
	LabelComputeContainer = "ai.gpuworks.compute_container"
	LabelGeneration       = "ai.gpuworks.compute-container-generation"
	LabelBinding          = "ai.gpuworks.compute-container-binding"
)

// ContainerName is the container of compute container id.
func ContainerName(id string) string { return proto.ComputeContainerPrefix + id }

// ImagePuller walks an image's pull candidates until one works, and pushes
// images (*imagepull.Puller, the node's one puller).
type ImagePuller interface {
	Push(ctx context.Context, driver runtime.Driver, ref, target string) error
	Walk(ctx context.Context, driver runtime.Driver, cands []proto.ImagePullCandidate, opts imagepull.Options, h imagepull.Hooks) (imagepull.Result, error)
	// Program asks a registry what an image runs by itself.
	Program(ctx context.Context, driver runtime.Driver, cands []proto.ImagePullCandidate) (entrypoint, cmd []string, err error)
}

// Quota puts a project quota on a directory (xfsquota.Tool).
type Quota interface {
	Apply(dir string, project uint32, limit int64) error
}

// Disks holds a data volume's files in a disk image (volumedisk.Tool).
type Disks interface {
	// Attach makes the disk in the file image available at the directory
	// mount, making or growing it to size bytes.
	Attach(ctx context.Context, image, mount string, size int64) error
	Attached(mount string) (bool, error)
	Used(mount string) (int64, error)
	Detach(ctx context.Context, mount string) error
	// Release lets another node attach a detached disk.
	Release(image string) error
}

// Config wires a Manager to the node. Only Driver is required.
type Config struct {
	Log *slog.Logger
	// Driver is the node's current container runtime (it can change).
	Driver func() runtime.Driver
	// Puller pulls images; nil makes a private one.
	Puller ImagePuller
	// Report sends one status to the server; the caller bounds progress.
	Report func(proto.ComputeContainerStatus)
	// Network is the node's effective network configuration (its proxy).
	Network func() proto.NetworkConfig
	// StorageRoot resolves a storage on this node.
	StorageRoot func(storageID uint) (storagefiles.Root, error)
	// StorageDo runs a filesystem call under a storage with a time limit (the
	// guard against a hung NFS); nil runs it directly.
	StorageDo func(storageID uint, op string, timeout time.Duration, fn func() error) error
	// StateDir is the agent's state directory: markers and access files go
	// below StateDir/compute-containers.
	StateDir string
	// Labels are added to every container the Manager makes.
	Labels map[string]string
	// Timezone is the node's time zone name; nil reads the host's.
	Timezone func() string
	// GrantDevices gives a container its cards through the node's device
	// injection; with no indexes it grants none.
	GrantDevices func(cc *runtime.WorkloadSpec, indexes []int) error
	// ResourceLimits is why the runtime cannot enforce CPU and memory limits,
	// "" when it can.
	ResourceLimits func(ctx context.Context) string
	// Privileged reports whether the agent runs as root on Linux; nil asks
	// the host.
	Privileged func() bool
	// Command runs the node's commands for the network and its filter; nil
	// runs them on the host.
	Command ccnet.Runner
	// Dial connects inside a container's network namespace; nil is
	// netnsdial.Dial.
	Dial func(ctx context.Context, pid, port int, verify netnsdial.Verify) (net.Conn, error)
	// ShowLimits makes the container of process pid see its own CPU and memory
	// where programs look for the machine's, asked each time the container is
	// looked at; verify says whether pid is still the container's. It returns
	// which of them the container sees. nil is lxcfs.Viewer's.
	ShowLimits func(pid int, verify func() error) (lxcfs.Shown, error)
	// Executable is the agent's own, which runs in every container (package
	// ccguest); empty is this process's.
	Executable string
	// ProcRoot is the host's /proc, the default when empty.
	ProcRoot string
	// HostRoot is the host's file system, "/" when empty.
	HostRoot string
	// Quota limits data volumes that are directories, Disks makes those that
	// are disk images; nil are the host's own (xfsquota.Tool, volumedisk.Tool).
	Quota Quota
	Disks Disks

	// Timings; zero selects the defaults below.
	Poll         time.Duration // how often a container is looked at
	Backoff      time.Duration // wait before retrying a step that did not finish
	ModelWait    time.Duration // for a model whose directory is not there yet
	StatsEvery   time.Duration // between two CPU and memory samples
	FilterEvery  time.Duration // between two applications of the packet filter
	MeasureEvery time.Duration // between two disk measurements of a compute container
	MeasureTick  time.Duration // how often a due measurement is looked for
}

// Defaults of Config's timings.
const (
	DefaultPoll         = 5 * time.Second
	DefaultBackoff      = 10 * time.Second
	DefaultModelWait    = 5 * time.Minute
	DefaultStatsEvery   = time.Minute
	DefaultFilterEvery  = time.Minute
	DefaultMeasureEvery = 10 * time.Minute
	DefaultMeasureTick  = 10 * time.Second
)

// Manager runs the node's compute containers.
type Manager struct {
	cfg    Config
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	workers map[string]*worker
	// leaving are the workers dropped from the list that have not ended: a
	// compute container listed again waits for its old one, so that two never work on
	// one container.
	leaving map[string]<-chan struct{}

	net     netKeeper
	access  sync.Mutex // one writer of the access directories at a time
	measure measurer
	volumes volumeHolds
	copies  volumeCopies
	pushes  imagePushes
	guest   guestProgram
}

// New returns a Manager; Close stops it.
func New(cfg Config) *Manager {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&cfg.Poll, DefaultPoll)
	def(&cfg.Backoff, DefaultBackoff)
	def(&cfg.ModelWait, DefaultModelWait)
	def(&cfg.StatsEvery, DefaultStatsEvery)
	def(&cfg.FilterEvery, DefaultFilterEvery)
	def(&cfg.MeasureEvery, DefaultMeasureEvery)
	def(&cfg.MeasureTick, DefaultMeasureTick)
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Puller == nil {
		cfg.Puller = imagepull.New(imagepull.Config{Log: cfg.Log})
	}
	if cfg.Network == nil {
		cfg.Network = func() proto.NetworkConfig { return proto.NetworkConfig{} }
	}
	if cfg.Timezone == nil {
		cfg.Timezone = hostTimezone
	}
	if cfg.Command == nil {
		cfg.Command = hostCommand
	}
	if cfg.Dial == nil {
		cfg.Dial = netnsdial.Dial
	}
	if cfg.ShowLimits == nil {
		cfg.ShowLimits = new(lxcfs.Viewer).Show
	}
	if cfg.Quota == nil {
		cfg.Quota = hostQuota()
	}
	if cfg.Disks == nil {
		cfg.Disks = volumedisk.Tool{}
	}
	if cfg.Privileged == nil {
		cfg.Privileged = hostPrivileged
	}
	if cfg.Executable == "" {
		cfg.Executable = "/proc/self/exe" // also after an upgrade replaced the file
	}
	if cfg.HostRoot == "" {
		cfg.HostRoot = "/"
	}
	if cfg.ProcRoot == "" {
		cfg.ProcRoot = "/proc"
	}
	m := &Manager{cfg: cfg, log: cfg.Log, workers: map[string]*worker{}, leaving: map[string]<-chan struct{}{}}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.guest.executable, m.guest.dir = cfg.Executable, m.stateDir
	m.net.kick = make(chan struct{}, 1)
	m.wg.Add(2)
	go func() { defer m.wg.Done(); m.keepFilter() }()
	go func() { defer m.wg.Done(); m.measureLoop() }()
	return m
}

// Close stops every worker. Containers keep running.
func (m *Manager) Close() {
	m.mu.Lock()
	m.cancel()
	m.mu.Unlock()
	m.wg.Wait()
}

// ApplySync applies the compute container part of a full desired state: every listed
// compute container is brought along and reports its last status again; a worker of a
// compute container no longer listed stops looking after it (its container is left as
// it is). A nil network is an empty policy.
func (m *Manager) ApplySync(_ context.Context, specs []proto.ComputeContainer, network *proto.ComputeContainerNetwork) {
	if network == nil {
		network = &proto.ComputeContainerNetwork{}
	}
	m.setPolicy(*network)
	m.apply(specs, true)
}

// ApplyUpdate applies the changed compute containers of an incremental update; a nil
// network leaves the policy as it is.
func (m *Manager) ApplyUpdate(_ context.Context, specs []proto.ComputeContainer, network *proto.ComputeContainerNetwork) {
	if network != nil {
		m.setPolicy(*network)
	}
	m.apply(specs, false)
}

func (m *Manager) apply(specs []proto.ComputeContainer, full bool) {
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return // closed
	}
	listed := map[string]bool{}
	for _, spec := range specs {
		if !proto.ValidComputeContainerID(spec.ID) {
			m.log.Warn("compute container with an invalid id ignored", "id", spec.ID)
			continue
		}
		listed[spec.ID] = true
		m.upsertLocked(spec)
	}
	if full {
		for id, w := range m.workers {
			if !listed[id] {
				w.interruptLocked()
				w.leaveLocked()
			}
			w.resend = true
			w.wake()
		}
	}
	m.mu.Unlock()
	// Outside the lock: a change of access must not wait for a worker that is
	// pulling or committing.
	for id := range listed {
		m.writeAccess(id)
	}
}

// upsertLocked hands a body to its worker. A change of what the compute container is
// to be interrupts what the worker is doing; one of the desired state,
// generation, binding or start also lets go of a failure it holds to. A new
// start of a body the worker already held restarts a container that still
// runs (a stop and a start merged into one body); the first body a worker
// gets (an agent that restarted) adopts the container as it is. A change of
// access, limits or name alone interrupts nothing.
func (m *Manager) upsertLocked(spec proto.ComputeContainer) {
	w := m.workers[spec.ID]
	if w == nil {
		w = &worker{m: m, id: spec.ID, kick: make(chan struct{}, 1), done: make(chan struct{})}
		// Before the first step: the storages must not be taken from under a
		// container that already runs.
		if mk, err := m.readMarker(spec.ID); err == nil {
			w.bound = mk.Sources
		}
		m.workers[spec.ID] = w
		previous := m.leaving[spec.ID]
		delete(m.leaving, spec.ID)
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer close(w.done)
			if previous != nil {
				<-previous // interrupted, so it ends soon
			}
			w.run()
			m.mu.Lock()
			if m.leaving[w.id] == w.done {
				delete(m.leaving, w.id)
			}
			m.mu.Unlock()
		}()
	}
	old := w.spec
	lifecycle := !w.known || old.Desired != spec.Desired || old.Generation != spec.Generation ||
		old.Binding != spec.Binding || old.Start != spec.Start
	if w.known && spec.Start != old.Start && spec.Desired == proto.ComputeContainerDesiredRunning {
		w.restart = true
	}
	snapshot := snapshotSeq(old.Snapshot) != snapshotSeq(spec.Snapshot)
	w.spec, w.known = spec, true
	if !reflect.DeepEqual(old.Reach, spec.Reach) || !reflect.DeepEqual(old.HostNetwork, spec.HostNetwork) {
		m.net.changed()
	}
	if lifecycle {
		w.fresh = true
		if old.Generation != spec.Generation || spec.Desired == proto.ComputeContainerDesiredDeleted {
			m.measure.interrupt(spec.ID)
		}
	}
	if lifecycle || snapshot {
		w.interruptLocked()
	}
	w.wake()
}

func snapshotSeq(s *proto.ComputeContainerSnapshot) int64 {
	if s == nil {
		return 0
	}
	return s.Seq
}

// IDs are the compute containers this agent looks after, sorted.
func (m *Manager) IDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.workers))
	for id := range m.workers {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Cards are the cards this node's compute containers hold, each as often as
// compute containers hold it: those of a running container, else those of a
// compute container that is to run and has not failed. They are the platform's
// own, never somebody else's process.
func (m *Manager) Cards() (idents []string, indexes []int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.workers {
		cards := w.held
		if cards == nil {
			if !w.known || w.spec.Desired != proto.ComputeContainerDesiredRunning || w.failure != nil {
				continue
			}
			cards = &cardSet{idents: w.spec.GPUIdents, indexes: w.spec.GPUIndexes}
		}
		if len(cards.idents) > 0 && len(cards.idents) == len(cards.indexes) {
			idents = append(idents, cards.idents...)
			continue
		}
		indexes = append(indexes, cards.indexes...)
	}
	return idents, indexes
}

// toRun reports whether the compute container runs or is about to. The caller holds
// m.mu.
func (w *worker) toRun() bool {
	return w.held != nil || (w.known && w.spec.Desired == proto.ComputeContainerDesiredRunning && w.failure == nil)
}

// BoundDirs are the host directories bound into the compute containers' containers;
// running: only into those that run or are about to.
func (m *Manager) BoundDirs(running bool) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, w := range m.workers {
		if !running || w.toRun() {
			out = append(out, w.bound...)
		}
	}
	return out
}

// owned returns the body of a compute container this manager looks after.
func (m *Manager) owned(id string) (proto.ComputeContainer, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.workers[id]
	if w == nil || !w.known {
		return proto.ComputeContainer{}, false
	}
	return w.spec, true
}
