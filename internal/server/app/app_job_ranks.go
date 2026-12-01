package app

import (
	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The apps service serves the job run routes.
var _ api.AppJobsService = (*apps.Service)(nil)

// jobRankPlanner is the apps service's apps.RankPlanner: the ranks of a job
// run over several nodes reach each other the way a multi-node deployment's
// ranks do, on the network service and the planning rules (planning.PlanJobRanks,
// planning.JobNetworkGroups). It only adapts.
type jobRankPlanner struct {
	st       *store.Store
	networks *network.Service
}

// nodes loads the nodes in the given order, full rows (vendor, runtime,
// network inventory).
func (p jobRankPlanner) nodes(ids []uint) ([]store.Node, error) {
	out := make([]store.Node, 0, len(ids))
	for _, id := range ids {
		node, err := p.st.NodeByID(id)
		if err != nil {
			return nil, err
		}
		out = append(out, *node)
	}
	return out, nil
}

func (p jobRankPlanner) PlanRanks(nodeIDs []uint, withCards bool) ([]apps.RankPlan, error) {
	nodes, err := p.nodes(nodeIDs)
	if err != nil {
		return nil, err
	}
	ranks, err := planning.PlanJobRanks(nodes, p.networks.ComputeGroup, withCards)
	if err != nil {
		return nil, err
	}
	out := make([]apps.RankPlan, 0, len(ranks))
	for _, r := range ranks {
		out = append(out, apps.RankPlan{NodeID: r.NodeID, Address: r.Address, Env: r.Env, DockerArgs: r.DockerArgs})
	}
	return out, nil
}

func (p jobRankPlanner) NetworkGroups(nodeIDs []uint) ([]apps.NetworkGroup, map[uint]apps.RankNode, error) {
	nodes, err := p.nodes(nodeIDs)
	if err != nil {
		return nil, nil, err
	}
	resolved, err := p.networks.Resolve(nodes)
	if err != nil {
		return nil, nil, err
	}
	groups, byNode := planning.JobNetworkGroups(nodes, resolved)
	out := make([]apps.NetworkGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, apps.NetworkGroup{Key: g.Key, Name: g.Name, Type: g.Type})
	}
	info := make(map[uint]apps.RankNode, len(nodes))
	for _, node := range nodes {
		info[node.ID] = apps.RankNode{Groups: byNode[node.ID], VendorOK: accelerator.MultiNodeJobs(node.GPUVendor)}
	}
	return out, info, nil
}
