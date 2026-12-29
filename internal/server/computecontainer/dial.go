package computecontainer

import (
	"context"
	"net"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Dial connects to a TCP port inside compute container id. Whoever asks has checked
// that it may (Allow): the terminal, the SSH gateway and the ports all come in
// here.
func (s *Service) Dial(ctx context.Context, id string, port int) (net.Conn, error) {
	cc, err := s.Store.GetComputeContainerAcrossTenants(id)
	if err != nil {
		return nil, refusal(cc, err)
	}
	if cc.State != proto.ComputeContainerRunning {
		return nil, stateConflict(cc)
	}
	node, err := s.nodeName(cc)
	if err != nil {
		return nil, err
	}
	return s.Nodes.OpenComputeContainerTunnel(ctx, node.UUID, cc.ID, port)
}

func (s *Service) nodeName(cc ccrow.ComputeContainer) (ccrow.NodeName, error) {
	names, err := s.Store.ComputeContainerNodeNames([]uint{cc.NodeID})
	if err != nil {
		return ccrow.NodeName{}, err
	}
	node, ok := names[cc.NodeID]
	if !ok {
		return node, notFound("compute_container")
	}
	return node, nil
}
