package deployment

import (
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// ComputeGroup picks the network a group's ranks share and checks that it
// can carry the group (planning.SharedNetwork).
func (s *Service) ComputeGroup(nodes []*store.Node) (netplan.Group, error) {
	return s.ComputeGroupForParallel(nodes, 1, 1)
}

// ComputeGroupForParallel is ComputeGroup with the deployment's
// pipeline- and data-parallel degrees (planning.SharedNetworkForParallel).
func (s *Service) ComputeGroupForParallel(nodes []*store.Node, pp, dp int) (netplan.Group, error) {
	return planning.SharedNetworkForParallel(s.networks(), plainNodes(nodes), pp, dp)
}

func (s *Service) resolveRankNetworkGroup(nodes []*store.Node) (netplan.Group, error) {
	return planning.ResolveSharedNetwork(s.networks(), plainNodes(nodes))
}

func plainNodes(nodes []*store.Node) []store.Node {
	plain := make([]store.Node, len(nodes))
	for i, n := range nodes {
		plain[i] = *n
	}
	return plain
}

func requestPP(req *dto.DeployRequest) int {
	if req != nil && req.Placement != nil && req.Placement.PP != nil && *req.Placement.PP > 0 {
		return *req.Placement.PP
	}
	return 1
}

// computeFallbackWarning tells the operator a group falls back to the
// management network although some ranks have a compute network.
func computeFallbackWarning(group netplan.Group) []messages.Warning {
	if !group.FellBack {
		return nil
	}
	return []messages.Warning{messages.NewWarning(messages.WarningComputeNetworkFallback, nil)}
}
