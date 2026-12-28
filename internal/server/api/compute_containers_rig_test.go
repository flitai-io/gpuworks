package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccentry"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/portgateway"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

// computeContainerNodes are connected nodes whose agents run compute containers and
// answer nothing: pushes are dropped and calls fail as an old agent's do.
type computeContainerNodes struct{}

func (computeContainerNodes) HasCap(string, string) bool                 { return true }
func (computeContainerNodes) PushToNode(string, proto.StateUpdate) error { return nil }
func (computeContainerNodes) CallNode(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, errors.New("unknown method")
}
func (computeContainerNodes) OpenComputeContainerTunnel(context.Context, string, string, int) (net.Conn, error) {
	return nil, errors.New("no tunnel")
}
func (computeContainerNodes) ImagePullPlan(uint, string) ([]proto.ImagePullCandidate, error) {
	return nil, nil
}

type noGPUMetrics struct{}

func (noGPUMetrics) GPUPercent(context.Context, time.Time) (map[string]map[int]float64, error) {
	return nil, nil
}

// computeContainersOn is the service as the server wires it, over st, on a site whose
// ports have names under apps.example.com.
func computeContainersOn(st *store.Store) *computecontainer.Service {
	return computecontainer.New(computecontainer.Config{Entry: ccentry.Addresses{Keys: portgateway.NewKeys("m"), HTTP: serverconfig.HTTPEntry{Scheme: "https", Domain: "apps.example.com"}}, Store: st, InTenant: computecontainer.InTenant(st.InTenant), Nodes: computeContainerNodes{},
		Metrics: noGPUMetrics{}, ServerPorts: func() []int { return nil }})
}

// computeContainerDoors gives rig terminals whose agent hangs up at once.
func computeContainerDoors(rig *tokenRig) {
	rig.deps.Online = func(string) bool { return true }
	rig.deps.Terminal.Sessions = webterm.New(rig.st.WebTermRepo())
	rig.deps.Terminal.Open = func(string, string, string, uint16, uint16, int) (net.Conn, error) {
		s, c := net.Pipe()
		_ = c.Close()
		return s, nil
	}
	rig.h = Router(rig.deps)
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
