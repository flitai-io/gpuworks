package deployment

import (
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// ComputeGroup picks the network a group's ranks share and checks that it
// can carry the group (planning.SharedNetwork).
func (s *Service) ComputeGroup(nodes []*store.Node) (netplan.Group, error) {
	plain := make([]store.Node, len(nodes))
	for i, n := range nodes {
		plain[i] = *n
	}
	return planning.SharedNetwork(s.networks(), plain)
}

// computeFallbackWarning tells the operator a group falls back to the
// management network although some ranks have a compute network.
func computeFallbackWarning(group netplan.Group) []messages.Warning {
	if !group.FellBack {
		return nil
	}
	return []messages.Warning{messages.NewWarning(messages.WarningComputeNetworkFallback, nil)}
}
