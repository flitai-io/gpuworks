package planning

import (
	"errors"
	"fmt"
	"strconv"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A multi-node job run (docs/how-to/run-apps.md) is one container per node,
// its ranks meeting at rank 0. Its ranks reach each other the way the ranks
// of a multi-node deployment do: over the network the group shares
// (network.Service.ComputeGroup), checked by the same rule
// (CheckGroupNetwork), each advertising the address GroupPeers gives it and
// getting the environment and container options an inference rank on that
// network gets (deploy.RankNetworkEnv, deploy.RankNetworkDockerArgs).

// JobRank is one rank of a multi-node job run as the network plans it.
type JobRank struct {
	NodeID uint
	// Address is the rank's NODE_ADDR: its address on the network the
	// ranks share (GroupPeers); rank 0's is every rank's MASTER_ADDR.
	Address string
	// Env selects that network for the collective library
	// (NCCL_SOCKET_IFNAME, NCCL_IB_*, ...).
	Env map[string]string
	// DockerArgs are the container options the network needs: the RDMA
	// devices and limits on a host RDMA network, none otherwise.
	DockerArgs []string
}

// PlanJobRanks plans the ranks of a run over nodes, rank 0 first: the
// network they share, each rank's address on it and what its container
// needs. computeGroup is network.Service.ComputeGroup. A run whose ranks
// hold cards (withCards) runs only on vendors that declare multi-node jobs
// (accelerator.MultiNodeJobs) and must pass CheckGroupNetwork; a CPU-only
// run only needs a shared network. The errors are product errors.
func PlanJobRanks(nodes []store.Node, computeGroup func([]store.Node) (netplan.Group, error), withCards bool) ([]JobRank, error) {
	if withCards {
		for _, node := range nodes {
			if !accelerator.MultiNodeJobs(node.GPUVendor) {
				vendor := accelerator.NormalizeVendor(node.GPUVendor)
				return nil, messages.NewProductError(messages.ErrorAppJobMultiNodeVendor,
					fmt.Sprintf("node %s has %s cards, whose job runs do not span nodes", node.DisplayName(), vendor),
					map[string]any{"node": node.DisplayName(), "vendor": vendor})
			}
		}
	}
	group, err := computeGroup(nodes)
	var groupErr *netplan.GroupError
	if errors.As(err, &groupErr) {
		return nil, messages.NewProductError(messages.ErrorAppJobComputeGroup, groupErr.Error(), map[string]any{
			"reason": groupErr.Reason, "node": groupErr.Node.Name, "other": groupErr.Other.Name,
			"network": groupErr.Network, "expected": groupErr.Expected,
		})
	}
	if err != nil {
		return nil, err
	}
	if withCards {
		if err := CheckGroupNetwork(nodes, group); err != nil {
			return nil, err
		}
	}
	ptrs := make([]*store.Node, len(nodes))
	for i := range nodes {
		ptrs[i] = &nodes[i]
	}
	peers := GroupPeers(ptrs, group)
	out := make([]JobRank, 0, len(nodes))
	for i, node := range nodes {
		rank := JobRank{NodeID: node.ID}
		if len(peers) == len(nodes) {
			rank.Address = peers[i].NodeAddr
		} else {
			rank.Address = RoutableHost(&nodes[i])
		}
		if rank.Address == "" {
			return nil, messages.NewProductError(messages.ErrorAppJobComputeGroup,
				fmt.Sprintf("node %s has no address on network %s", node.DisplayName(), group.Network.Name),
				map[string]any{"reason": netplan.ComputeNone, "node": node.DisplayName(), "other": "", "network": group.Network.Name, "expected": ""})
		}
		if compute, ok := group.Ranks[node.ID]; ok {
			_, _, cn := rankNetwork(compute)
			rank.Env = deploy.RankNetworkEnv(node.GPUVendor, len(nodes), rank.Address, cn)
			rank.DockerArgs = deploy.RankNetworkDockerArgs(cn)
		}
		out = append(out, rank)
	}
	return out, nil
}

// JobNetworkGroup is a set of nodes that may run a multi-node job together:
// the nodes on one compute network, or the nodes whose management network
// may carry compute traffic. Any of a group's nodes share a network
// (netplan.ComputeGroup picks it for them).
type JobNetworkGroup struct {
	Key  string // "network-<id>", or netplan.ManagementName
	Name string // the network's name
	Type string // a netplan type
}

// JobNetworkGroups are the groups the given nodes fall in, in first-seen
// order, and each node's group keys (a node may be in two: its compute
// network's and the management network's). resolved covers the nodes
// (network.Service.Resolve).
func JobNetworkGroups(nodes []store.Node, resolved netplan.Resolution) ([]JobNetworkGroup, map[uint][]string) {
	var groups []JobNetworkGroup
	seen := map[string]bool{}
	byNode := make(map[uint][]string, len(nodes))
	add := func(nodeID uint, g JobNetworkGroup) {
		if !seen[g.Key] {
			seen[g.Key] = true
			groups = append(groups, g)
		}
		byNode[nodeID] = append(byNode[nodeID], g.Key)
	}
	for _, node := range nodes {
		if r, ok := resolved.For(node.ID, netplan.RoleCompute); ok && !r.IsManagement() {
			add(node.ID, JobNetworkGroup{Key: "network-" + strconv.FormatUint(uint64(r.Network.ID), 10), Name: r.Network.Name, Type: r.Network.Type})
		}
		if netplan.ComputeOnManagement(network.Node(node)) {
			m := netplan.Management()
			add(node.ID, JobNetworkGroup{Key: netplan.ManagementName, Name: m.Name, Type: m.Type})
		}
	}
	return groups, byNode
}
