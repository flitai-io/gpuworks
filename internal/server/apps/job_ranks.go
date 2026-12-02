package apps

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Runs over several nodes (docs/how-to/run-apps.md, ADR 0114): one rank per
// node, rank 0 the master, every rank on as many idle cards, all claimed in
// one transaction. The ranks meet at MASTER_ADDR:MASTER_PORT over the
// network a multi-node deployment's ranks would share; this package does
// not pick that network itself, it asks a RankPlanner, which the app
// package builds on the network service and the planning rules the
// deployments use.

// RankPlanner plans how the ranks of a run over several nodes reach each
// other. Its errors are product errors (no shared network, a vendor whose
// runs do not span nodes, a network the cards cannot use).
type RankPlanner interface {
	// PlanRanks plans the ranks on nodeIDs, rank 0 first; withCards says
	// the ranks hold cards.
	PlanRanks(nodeIDs []uint, withCards bool) ([]RankPlan, error)
	// NetworkGroups are the sets of nodes among nodeIDs that can run
	// together, and for each node the groups it is in and whether its
	// cards' vendor runs multi-node jobs.
	NetworkGroups(nodeIDs []uint) ([]NetworkGroup, map[uint]RankNode, error)
}

// RankPlan is one rank as the network plans it: its address on the network
// the ranks share (NODE_ADDR; rank 0's is MASTER_ADDR), the environment that
// selects that network for the collective library, and the container
// options it needs.
type RankPlan struct {
	NodeID     uint
	Address    string
	Env        map[string]string
	DockerArgs []string
}

// NetworkGroup is one set of nodes that can run together ("network-<id>" or
// "management").
type NetworkGroup struct {
	Key, Name, Type string
}

// RankNode is what the planner knows of one node for the form.
type RankNode struct {
	Groups []string
	// VendorOK: the node's cards' vendor runs multi-node jobs (or it has
	// none).
	VendorOK bool
}

// jobStartTimeout is how long a run over several nodes may take, from its
// creation, until every rank has run: past it the run fails with
// proto.ErrorAppJobStartTimeout, the first rank that has not run failing,
// and the others are canceled. It covers every rank's image pull.
var jobStartTimeout = 30 * time.Minute

// Why a node cannot be a rank of a run over several nodes
// (dto.AppJobNodeOption.MultiNodeReason).
const (
	rankNodeAgent  = "agent"
	rankNodeVendor = "vendor"
)

// placement is one rank as the request names it: its cards named (gpus) or
// by rule.
type placement struct {
	nodeUUID string
	gpus     []int
	rule     *approw.CardRule
}

func ranksInvalid(reason, message string, params map[string]any) error {
	params["reason"] = reason
	return messages.NewProductError(messages.ErrorAppJobRanksInvalid, message, params)
}

// placements are the ranks a request asks for, checked against the job:
// within its node range, every rank that names its cards as many as rank 0
// (ranks whose cards a rule picks are checked when the rule is resolved).
func placements(svc *appspec.Service, req dto.AppJobRunCreateRequest) ([]placement, error) {
	var out []placement
	if len(req.Ranks) > 0 {
		if strings.TrimSpace(req.NodeUUID) != "" || len(req.GPUIndexes) > 0 || req.GPUs != nil {
			return nil, ranksInvalid("both_forms", "give either ranks or node_uuid and gpu_indexes (or gpus), not both", map[string]any{})
		}
		for _, r := range req.Ranks {
			rule, err := cardRule(svc, r.GPUIndexes, r.GPUs)
			if err != nil {
				return nil, err
			}
			out = append(out, placement{nodeUUID: strings.TrimSpace(r.NodeUUID), gpus: r.GPUIndexes, rule: rule})
		}
	} else {
		rule, err := cardRule(svc, req.GPUIndexes, req.GPUs)
		if err != nil {
			return nil, err
		}
		out = []placement{{nodeUUID: strings.TrimSpace(req.NodeUUID), gpus: req.GPUIndexes, rule: rule}}
	}
	nodes := svc.Job.Nodes
	if nodes.Min < 1 {
		nodes.Min = 1
	}
	if nodes.Max < nodes.Min {
		nodes.Max = nodes.Min
	}
	if len(out) < nodes.Min || len(out) > nodes.Max {
		return nil, ranksInvalid("count", fmt.Sprintf("job %s runs on %d to %d nodes; %d given", svc.Name, nodes.Min, nodes.Max, len(out)),
			map[string]any{"min": nodes.Min, "max": nodes.Max, "given": len(out)})
	}
	for rank, p := range out {
		if p.rule != nil {
			continue
		}
		if err := checkGPUs(svc, p.gpus); err != nil {
			return nil, err
		}
		if out[0].rule == nil && len(p.gpus) != len(out[0].gpus) {
			return nil, messages.NewProductError(messages.ErrorAppJobRankGPUsMismatch,
				fmt.Sprintf("rank %d names %d cards where rank 0 names %d; every rank holds as many", rank, len(p.gpus), len(out[0].gpus)),
				map[string]any{"rank": rank, "given": len(p.gpus), "want": len(out[0].gpus)})
		}
	}
	return out, nil
}

// rankNodes are the nodes of the ranks, each able to take its rank: the
// node a single-node run names (the instance's when none), or, for a run
// over several nodes, a node of its own per rank whose agent runs ranks.
func (s *Service) rankNodes(inst approw.Instance, spec *appspec.Spec, ps []placement) ([]approw.Node, error) {
	out := make([]approw.Node, 0, len(ps))
	seen := map[uint]bool{}
	for _, p := range ps {
		node, err := s.runNode(inst, spec, p.nodeUUID)
		if err != nil {
			return nil, err
		}
		if seen[node.ID] {
			return nil, ranksInvalid("duplicate_node", "node "+node.Name+" is named for two ranks; each rank runs on a node of its own",
				map[string]any{"node": node.Name})
		}
		seen[node.ID] = true
		if len(ps) > 1 && !hasCap(s.nodes.NodeCaps(node.UUID), proto.CapAppJobRanks) {
			return nil, messages.NewProductError(messages.ErrorAppJobNodeIneligible,
				"node "+node.Name+" cannot run a rank of a run over several nodes (agent)",
				map[string]any{"node": node.Name, "reason": jobNodeAgent})
		}
		out = append(out, node)
	}
	return out, nil
}

// errNoRankPlanner: the server was built without a planner for runs over
// several nodes.
var errNoRankPlanner = errors.New("runs over several nodes are not available on this server")

// planRanks plans the ranks on nodes (more than one).
func (s *Service) planRanks(nodeIDs []uint, withCards bool) ([]RankPlan, error) {
	if s.ranks == nil {
		return nil, errNoRankPlanner
	}
	plans, err := s.ranks.PlanRanks(nodeIDs, withCards)
	if err != nil {
		return nil, err
	}
	if len(plans) != len(nodeIDs) {
		return nil, fmt.Errorf("planned %d ranks for %d nodes", len(plans), len(nodeIDs))
	}
	return plans, nil
}

// usedPorts are the ports of a node its instances and the master ports of
// its runs that have not ended hold.
func (s *Service) usedPorts(nodeID uint) (map[int]bool, error) {
	rows, err := s.store.AppInstancesForNode(nodeID)
	if err != nil {
		return nil, err
	}
	used := map[int]bool{}
	for _, row := range rows {
		used[row.WebPort], used[row.GatewayPort] = true, true
	}
	if js, err := s.jobStore(); err == nil {
		ports, err := js.AppJobMasterPorts(nodeID)
		if err != nil {
			return nil, err
		}
		for port := range ports {
			used[port] = true
		}
	}
	return used, nil
}

// pickMasterPort is the first port of the apps' range on node that no
// instance and no run holds; s.placeMu is held.
func (s *Service) pickMasterPort(node approw.Node) (int, error) {
	used, err := s.usedPorts(node.ID)
	if err != nil {
		return 0, err
	}
	for port := s.ports.Start; port <= s.ports.End; port++ {
		if !used[port] {
			return port, nil
		}
	}
	return 0, messages.NewProductError(messages.ErrorAppPortsExhausted, "node "+node.Name+" has no free port for the run's ranks to meet at",
		map[string]any{"node": node.Name, "start": s.ports.Start, "end": s.ports.End})
}

// rankUnreachable reports whether a rank's node cannot take up a change to
// its run now: deleted, offline, or an agent without job runs.
func (s *Service) rankUnreachable(rank approw.JobRank) bool {
	node, err := s.store.AppNodeByID(rank.NodeID)
	return err != nil || !s.nodes.Online(node.UUID) || !hasCap(s.nodes.NodeCaps(node.UUID), proto.CapAppJobs)
}

// cancelUnreachable ends, canceled, the ranks of a canceling run that their
// nodes never took up and cannot take up now, so the run does not wait for
// a node that would only start nothing.
func (s *Service) cancelUnreachable(js JobStore, run approw.JobRun) {
	for _, rank := range run.Ranks {
		if rank.State != proto.AppJobPending || !s.rankUnreachable(rank) {
			continue
		}
		if _, err := js.EndAppJobRunRank(run.ID, rank.Rank, proto.AppJobCanceled, "", "canceled before the job started"); err != nil {
			s.log.Warn("cancel a rank its node never took up", "run", run.ID, "rank", rank.Rank, "err", err)
		}
	}
}

// allRanksReady reports whether every rank of a run that has not ended has
// its image (ready or further).
func allRanksReady(run approw.JobRun) bool {
	for _, rank := range run.Ranks {
		if !proto.AppJobRunFinal(rank.State) && rank.State != proto.AppJobReady && rank.State != proto.AppJobRunning {
			return false
		}
	}
	return true
}

// rankEnv are the rank variables of rank on a run over several nodes, as
// the container's environment carries them.
func rankEnv(values appspec.RankValues) map[string]string {
	return map[string]string{
		appspec.VarNNodes:     strconv.Itoa(values.NNodes),
		appspec.VarNodeRank:   strconv.Itoa(values.NodeRank),
		appspec.VarNodeAddr:   values.NodeAddr,
		appspec.VarMasterAddr: values.MasterAddr,
		appspec.VarMasterPort: strconv.Itoa(values.MasterPort),
	}
}

// failureDTO is how a run, or one of its ranks, failed on the wire.
func failureDTO(code, message string, exitCode *int, node string, rank *int) *dto.AppJobRunFailure {
	out := &dto.AppJobRunFailure{Code: code, Params: map[string]string{}, Message: message}
	if exitCode != nil {
		out.Params["exit_code"] = strconv.Itoa(*exitCode)
	}
	if code == proto.ErrorAppJobNodeLost {
		out.Params["node"] = node
	}
	if code == proto.ErrorAppJobStartTimeout {
		out.Params["minutes"] = strconv.Itoa(int(jobStartTimeout / time.Minute))
	}
	if rank != nil {
		out.Params["rank"] = strconv.Itoa(*rank)
	}
	return out
}

// ranksDTO are a run's ranks on the wire.
func ranksDTO(run approw.JobRun, n *names) []dto.AppJobRunRank {
	out := make([]dto.AppJobRunRank, 0, len(run.Ranks))
	for _, rank := range run.Ranks {
		node := n.node(rank.NodeID)
		r := dto.AppJobRunRank{
			Rank: rank.Rank, NodeUUID: node.UUID, NodeName: node.Name, GPUIndexes: append([]int{}, rank.GPUIndexes...),
			State: rank.State, ExitCode: copyExit(rank.ExitCode),
		}
		if rank.State == proto.AppJobFailed {
			r.Failure = failureDTO(rank.Code, rank.Message, rank.ExitCode, node.Name, nil)
		}
		out = append(out, r)
	}
	return out
}

func copyExit(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// rankOptions fills in, for a job that spans several nodes, which eligible
// nodes can be ranks and the network groups they fall in.
func (s *Service) rankOptions(svc *appspec.Service, out *dto.AppJobOptions, nodes []approw.Node) error {
	if !svc.Job.MultiNode() || s.ranks == nil {
		return nil
	}
	var ids []uint
	for i, opt := range out.Nodes {
		if opt.Eligible {
			ids = append(ids, nodes[i].ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	groups, byNode, err := s.ranks.NetworkGroups(ids)
	if err != nil {
		return err
	}
	for _, g := range groups {
		out.NetworkGroups = append(out.NetworkGroups, dto.AppJobNetworkGroup{Key: g.Key, NetworkName: g.Name, NetworkType: g.Type})
	}
	withCards := svc.Job.GPUs.Min > 0
	for i := range out.Nodes {
		opt := &out.Nodes[i]
		if !opt.Eligible {
			continue
		}
		info := byNode[nodes[i].ID]
		opt.NetworkGroups = append(opt.NetworkGroups, info.Groups...)
		switch {
		case !hasCap(s.nodes.NodeCaps(nodes[i].UUID), proto.CapAppJobRanks):
			opt.MultiNodeReason = rankNodeAgent
		case withCards && !info.VendorOK:
			opt.MultiNodeReason = rankNodeVendor
		}
	}
	return nil
}
