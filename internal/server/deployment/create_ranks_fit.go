package deployment

import (
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func previewPDLaunch(pd *planning.PDPlacement, mode pdmode.Mode, role string, unit planning.PDUnit, rank int, topology planning.DistTopology, leaderAddress string) planning.PDRankLaunch {
	ports := planning.PDRankPorts{SideChannel: planning.PreviewAPIPort + 1, LeaderAddress: leaderAddress, LeaderSideChannel: planning.PreviewAPIPort + 1}
	if mode.MasterPorts(role, pd.TP(role), unit.MultiNode()) > 0 {
		ports.Master = deploy.DefaultMasterPort
	}
	return pd.RankLaunch(mode, role, unit, rank, topology, ports)
}

// Two units of one role can use different cards on the same node. Their
// local rank numbers both start at zero, so preserve the unit as well.
func identifyPDUnit(out *planning.Output, index, count int) {
	if count <= 1 {
		return
	}
	for _, w := range []*messages.Warning{out.ManualStartupWarning(), out.ForeignOccupancyStartupWarning()} {
		if w != nil {
			w.Params["unit"] = index
		}
	}
}

// rankOfUnit names one rank of a multi-node or PD launch in its refusal. Units
// is how many units the role has; it is zero for a launch without PD.
type rankOfUnit struct {
	role        string
	unit, units int
	rank        int
}

// checkRanksCanEverFit refuses a multi-node or PD launch one of whose ranks
// could not run on its node even with nothing else on it, as the pool check
// does for a single node: the group would wait forever, and the PD ranks that
// do fit would hold their cards meanwhile. It reads only the nodes the
// validated rank list names. What only waiting fixes never refuses here
// (planning.Input.Unloaded). The warnings are those of ranks whose cards the
// operator chose above the startup estimate.
func (c *createState) checkRanksCanEverFit(overrides deploy.ContainerOverrides) ([]messages.Warning, error) {
	build := c.s.poolLaunch(c.req, c.eng, c.model, c.selection, c.placement, c.quick, c.launch.UserResidual, c.served, c.modelMount, c.componentMounts, overrides)
	var warnings []messages.Warning
	check := func(node *store.Node, topology planning.DistTopology, pd *planning.PDRankLaunch, at rankOfUnit) error {
		launch, layer, err := build(node)
		if err != nil {
			return err
		}
		launch.Topology = topology
		launch.MasterAddr, launch.MasterPort = c.req.MasterAddr, c.req.MasterPort
		if pd != nil {
			pd.Apply(&launch)
		}
		launch = launch.UnloadedPreview()
		plan, refusal, err := planning.PlanTemplateLaunch(c.ctx, c.s.d.Store, c.s.networks(), node, launch, layer)
		if refusal, err = planning.UnloadedRefusal(node, launch, plan, refusal, err); err != nil {
			return err
		}
		if refusal != nil {
			return rankNeverFits(node, at, *refusal)
		}
		identifyPDUnit(&plan.Output, at.unit, at.units)
		if w := plan.Output.ManualStartupWarning(); w != nil {
			warnings = append(warnings, *w)
		}
		return nil
	}
	if p := c.pdReq; p != nil {
		nodes := make(map[string]*store.Node, len(p.nodes))
		for _, node := range p.nodes {
			nodes[node.UUID] = node
		}
		for _, role := range p.mode.Roles {
			units := p.pd.Units(role)
			for index, unit := range units {
				rankNodes := pdRankNodes(unit.Ranks(), nodes)
				crossesSM90 := planning.ReplicaCrossesSM90(rankNodes)
				leader := p.group.Ranks[nodes[unit.NodeUUID].ID].IP
				for rank, node := range rankNodes {
					compute := p.group.Ranks[node.ID]
					topology, err := planning.RankTopology(node, &compute, planning.GroupRank{Ranks: len(rankNodes), Rank: rank, CrossesSM90: crossesSM90})
					if err != nil {
						return nil, err
					}
					launch := previewPDLaunch(p.pd, p.mode, role, unit, rank, topology, leader)
					if err := check(node, topology, &launch, rankOfUnit{role: role, unit: index, units: len(units), rank: rank}); err != nil {
						return nil, err
					}
				}
			}
		}
		return warnings, nil
	}
	group, err := c.s.ComputeGroupForParallel(c.distNodes, c.placement.PP, c.dp)
	if err != nil {
		return nil, err
	}
	nodes := make([]*store.Node, len(c.distNodes))
	for rank, target := range c.distNodes {
		node := c.node
		if rank > 0 {
			node, err = c.s.d.Store.NodeWithGPUs(target.UUID)
			if err != nil {
				return nil, err
			}
		}
		nodes[rank] = node
	}
	peers := planning.GroupPeers(nodes, group)
	crossesSM90 := planning.ReplicaCrossesSM90(nodes)
	for rank, node := range nodes {
		topology := planning.PreviewRankTopology(c.req.NNodes, rank, group.Ranks[node.ID])
		topology.Peers = peers
		topology.CrossesSM90 = crossesSM90
		if err := check(node, topology, nil, rankOfUnit{rank: rank}); err != nil {
			return nil, err
		}
	}
	return warnings, nil
}

// rankNeverFits is a rank's refusal as the product error the create answers.
func rankNeverFits(node *store.Node, at rankOfUnit, reason scheduler.Reason) error {
	params := map[string]any{"node": node.DisplayName(), "rank": at.rank, "reason": reason.Code, "reason_params": reason.Params}
	if reason.Message != "" {
		params["detail"] = reason.Message
	}
	if at.role != "" {
		params["role"] = at.role
	}
	if at.units > 1 {
		params["unit"] = at.unit
	}
	return productError(messages.ErrorDeploymentRankNeverFits, "a rank of the deployment could not fit its node even with nothing else on it", params)
}
