package app

import (
	"log/slog"
	"path/filepath"

	"gpuworks.ai/gpuworks/internal/agent/ccnet"
	"gpuworks.ai/gpuworks/internal/agent/computecontainers"
	"gpuworks.ai/gpuworks/internal/agent/conn"
	"gpuworks.ai/gpuworks/internal/agent/engine"
	"gpuworks.ai/gpuworks/internal/agent/imagepull"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Compute containers: package computecontainers owns their state and runs them. The
// composition root builds the Manager, holds it beside the node rather than
// in it, lends it what it needs as narrow functions, and tells the card
// occupancy which cards it holds.

// ComputeContainerHost is the host as the compute containers use it: whether
// the agent is privileged on it, what runs the commands of their network, and
// what makes the disks of their data volumes. Hermetic agents supply all, since
// theirs must not change the test machine.
type ComputeContainerHost struct {
	Privileged func() bool
	Command    ccnet.Runner
	Disks      computecontainers.Disks
}

// computeContainerNode is what the node lends the compute containers.
type computeContainerNode struct {
	engine    *engine.Engine
	stateDir  string
	driver    func() runtime.Driver
	puller    *imagepull.Puller
	network   func() proto.NetworkConfig
	storage   *storageRuntime
	report    func(proto.ComputeContainerStatus)
	occupancy *cardOccupancy
}

// startComputeContainers builds the node's compute container manager, nil without a
// container runtime or on a simulated node (whose containers would run on the
// real host).
func (a *Agent) startComputeContainers(log *slog.Logger, node computeContainerNode) *computecontainers.Manager {
	if node.engine == nil || a.cfg.SimulatedHost != nil {
		return nil
	}
	stateDir := node.stateDir
	if abs, err := filepath.Abs(stateDir); err == nil {
		stateDir = abs
	}
	cfg := computecontainers.Config{
		Log:            log,
		Driver:         node.driver,
		Report:         node.report,
		Network:        node.network,
		StorageRoot:    node.storage.filesRoot,
		StorageDo:      node.storage.do,
		StateDir:       stateDir,
		Labels:         map[string]string{engine.LabelStateDir: stateDir},
		GrantDevices:   node.engine.GrantDevices,
		ResourceLimits: node.engine.ResourceLimitsUnavailable,
		Privileged:     a.cfg.ComputeContainerHost.Privileged,
		Command:        a.cfg.ComputeContainerHost.Command,
		Disks:          a.cfg.ComputeContainerHost.Disks,
	}
	if node.puller != nil {
		// A nil *imagepull.Puller must not become a non-nil interface.
		cfg.Puller = node.puller
	}
	m := computecontainers.New(cfg)
	node.occupancy.setComputeContainerCards(m.Cards)
	node.storage.compute.set(m.BoundDirs)
	return m
}

// withComputeContainers makes c serve the node's compute containers, when it has any.
func withComputeContainers(c *conn.Conn, m *computecontainers.Manager) *conn.Conn {
	if m == nil {
		return c
	}
	return c.WithComputeContainers(m)
}

// computeContainerStatusReporter is the one path a compute container's status
// takes to the server: pull progress at most once a second, anything else at
// once.
func computeContainerStatusReporter(gate *progressGate, emit func(t string, d any)) func(proto.ComputeContainerStatus) {
	return func(st proto.ComputeContainerStatus) {
		gate.report("compute_container\x00"+st.ID, st.State+"\x00"+st.Code, st.State != proto.ComputeContainerPulling, func() {
			emit(proto.TStatusComputeContainer, st)
		})
	}
}
