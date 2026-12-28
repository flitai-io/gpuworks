package api

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// computeContainerNodes are connected nodes whose agents run compute containers and
// answer nothing: pushes are dropped and calls fail as an old agent's do.
type computeContainerNodes struct{}

func (computeContainerNodes) HasCap(string, string) bool                 { return true }
func (computeContainerNodes) PushToNode(string, proto.StateUpdate) error { return nil }
func (computeContainerNodes) CallNode(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, errors.New("unknown method")
}
func (computeContainerNodes) ImagePullPlan(uint, string) ([]proto.ImagePullCandidate, error) {
	return nil, nil
}

type noGPUMetrics struct{}

func (noGPUMetrics) GPUPercent(context.Context, time.Time) (map[string]map[int]float64, error) {
	return nil, nil
}

// computeContainersOn is the service as the server wires it, over st.
func computeContainersOn(st *store.Store) *computecontainer.Service {
	return computecontainer.New(computecontainer.Config{Store: st, InTenant: computecontainer.InTenant(st.InTenant), Nodes: computeContainerNodes{},
		Metrics: noGPUMetrics{}, ServerPorts: func() []int { return nil }})
}

// seedComputeContainer stores a compute container without cards, placed on node.
func seedComputeContainer(t *testing.T, st *store.Store, tenant store.TenantID, user, node uint, name string) ccrow.ComputeContainer {
	t.Helper()
	cc, err := st.AuditedComputeContainers(fixtureAudit()).InTenant(tenant).CreateComputeContainer(
		ccrow.ComputeContainer{UserID: user, Name: name, Image: "ubuntu:24.04", Ports: []ccrow.Port{{Port: 8888, Protocol: ccrow.PortHTTP, Visibility: ccrow.VisibilityPrivate}}},
		nil, ccrow.Claim{Candidates: []ccrow.Candidate{{NodeID: node, CPUMillis: 2000, MemoryBytes: 8 << 30, ShmBytes: 1 << 30}}})
	if err != nil {
		t.Fatal(err)
	}
	return cc
}

// reportComputeContainer has the node report state for cc as the server last told it.
func reportComputeContainer(t *testing.T, st *store.Store, cc ccrow.ComputeContainer, state string) {
	t.Helper()
	err := st.ApplyComputeContainerReportAcrossTenants(ccrow.Report{NodeID: cc.NodeID, ID: cc.ID, State: state,
		Generation: cc.Generation, Binding: cc.Binding, Start: cc.Start, Container: true})
	if err != nil {
		t.Fatal(err)
	}
}
