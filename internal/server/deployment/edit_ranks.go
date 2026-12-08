package deployment

import (
	"context"
	"errors"

	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// CheckEditedRanks trials the stored template and the proposed configuration
// on the members of each replica before an edit can be persisted.
func (s *Service) CheckEditedRanks(ctx context.Context, dep *store.Deployment, reqs map[string][]string, model *store.Model, listed []string) error {
	selection, err := planning.DeploymentTemplate(dep)
	if err != nil {
		return invalid(err)
	}
	if !(templateSelection{Placement: selection.Placement}).guardsLaunch() {
		return nil
	}
	for _, unit := range planning.ReplicaUnitsOf(dep, listed) {
		members := unit.Ranks()
		nodes := make([]*store.Node, 0, len(members))
		for _, member := range members {
			node, err := s.d.Store.NodeWithGPUs(member.NodeUUID)
			if err != nil {
				return internal(err)
			}
			nodes = append(nodes, node)
		}
		group, err := s.ComputeGroup(nodes)
		if err != nil {
			return invalid(err)
		}
		ranks := make([]planning.LaunchRequest, 0, len(nodes))
		for i, node := range nodes {
			rank, _, _, err := planning.DeploymentLaunch(dep, reqs, node, model, nil)
			if err != nil {
				return internal(err)
			}
			rank.AsStored = false
			rank.Topology = planning.PreviewRankTopology(len(nodes), i, group.Ranks[node.ID])
			if len(members[i].GPUIndexes) > 0 {
				rank.Placement.GPUIndexes = members[i].GPUIndexes
			}
			rank.ImplicitServedName = s.implicitServedName(node)
			ranks = append(ranks, rank.UnloadedPreview())
		}
		layout := ranks[0].Placement.Parallelism(len(nodes))
		_, err = s.trialDistributedRanks(ctx, ranks, layout)
		var refusal *rankRefusal
		var unresolved *planning.LaunchResolveError
		switch {
		case errors.As(err, &refusal):
			return invalid(refusal.productError())
		case errors.As(err, &unresolved):
			return invalid(err)
		case err != nil:
			return internal(err)
		}
	}
	return nil
}
