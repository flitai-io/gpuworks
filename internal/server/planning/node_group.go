package planning

import (
	"errors"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// SharedNetwork picks the network the nodes of a group share, the first being
// rank 0, and checks that it can carry the group (CheckGroupNetwork). Its
// refusals are product errors.
func SharedNetwork(networks GroupNetworks, nodes []store.Node) (netplan.Group, error) {
	return SharedNetworkForParallel(networks, nodes, 1, 1)
}

// ResolveSharedNetwork picks the network the nodes of a group share without
// running parallelism-dependent collective checks (CheckGroupNetworkForParallel).
// Its refusals are product errors.
func ResolveSharedNetwork(networks GroupNetworks, nodes []store.Node) (netplan.Group, error) {
	group, err := networks.ComputeGroup(nodes)
	var ge *netplan.GroupError
	if errors.As(err, &ge) {
		switch ge.Reason {
		case netplan.ComputeMixed:
			return group, messages.NewProductError(messages.ErrorComputeNetworkMixed, ge.Error(),
				map[string]any{"node": ge.Node.Name, "other": ge.Other.Name})
		case netplan.ComputeMismatch:
			return group, messages.NewProductError(messages.ErrorComputeNetworkMismatch, ge.Error(),
				map[string]any{"node": ge.Node.Name, "network": ge.Network, "other": ge.Other.Name, "expected": ge.Expected})
		default:
			return group, messages.NewProductError(messages.ErrorComputeNetworkNone, ge.Error(), map[string]any{"node": ge.Node.Name})
		}
	}
	return group, err
}

// SharedNetworkForParallel is SharedNetwork with the deployment's
// pipeline- and data-parallel degrees (CheckGroupNetworkForParallel).
func SharedNetworkForParallel(networks GroupNetworks, nodes []store.Node, pp, dp int) (netplan.Group, error) {
	group, err := ResolveSharedNetwork(networks, nodes)
	if err != nil {
		return group, err
	}
	return group, CheckGroupNetworkForParallel(nodes, group, pp, dp)
}

// GroupNode is one node of a group whose programs talk to each other.
type GroupNode struct {
	NodeID uint
	// Address is the node's on the network the group shares.
	Address string
	// Shared is that network on this node, and Networks are all it has, by role.
	Shared   netplan.Resolved
	Networks []netplan.Resolved
	// RDMA: the shared network needs the node's RDMA devices.
	RDMA bool
	// Env names the network to the collective libraries, as a rank of a
	// multi-node deployment has it.
	Env map[string]string
}

// NodeGroups says which nodes can run programs that talk to each other, and with
// what, from the networks loaded on them.
type NodeGroups struct {
	// Rows are the nodes (*store.Store), in the order asked for; one that does
	// not exist is store.ErrNotFound.
	Rows interface {
		NodesForGroup(ids []uint) ([]store.Node, error)
	}
	Networks interface {
		GroupNetworks
		Resolve(nodes []store.Node) (netplan.Resolution, error)
	}
}

// Of is what the nodes ids, in that order, use to talk to each other. Its refusals
// are product errors.
func (g NodeGroups) Of(ids []uint) ([]GroupNode, error) {
	nodes, err := g.Rows.NodesForGroup(ids)
	if err != nil {
		return nil, err
	}
	group, err := SharedNetwork(g.Networks, nodes)
	if err != nil {
		return nil, err
	}
	resolved, err := g.Networks.Resolve(nodes)
	if err != nil {
		return nil, err
	}
	out := make([]GroupNode, len(nodes))
	for i := range nodes {
		n := &nodes[i]
		shared := group.Ranks[n.ID]
		topology, err := RankTopology(n, &shared, GroupRank{Ranks: len(nodes), Rank: i})
		if err != nil {
			return nil, err
		}
		out[i] = GroupNode{NodeID: n.ID, Address: topology.NodeAddress, Shared: shared, Networks: resolved.Of(n.ID), RDMA: topology.Network.HostRDMA(),
			Env: deploy.ComputeNetworkEnv(deploy.Params{Vendor: n.GPUVendor, NNodes: len(nodes), NodeAddress: topology.NodeAddress, ComputeNetwork: topology.Network})}
	}
	return out, nil
}

// NetworkNodes are nodes on one network.
type NetworkNodes struct {
	Network netplan.Network
	Nodes   []uint
}

// Among splits the nodes ids by the network they would share: nodes of one
// part can be chosen together. A node may be in two, its compute network's and, last, the
// management network's, or in none. Of checks more: that each has what the
// network needs.
func (g NodeGroups) Among(ids []uint) ([]NetworkNodes, error) {
	nodes, err := g.Rows.NodesForGroup(ids)
	if err != nil {
		return nil, err
	}
	resolved, err := g.Networks.Resolve(nodes)
	if err != nil {
		return nil, err
	}
	compute := make(map[uint]netplan.Resolved, len(nodes))
	for _, r := range resolved {
		if r.Role == netplan.RoleCompute && !r.IsManagement() {
			compute[r.NodeID] = r
		}
	}
	var out []NetworkNodes
	at := map[uint]int{}
	management := NetworkNodes{Network: netplan.Management()}
	for i := range nodes {
		n := &nodes[i]
		if r, ok := compute[n.ID]; ok {
			if _, seen := at[r.Network.ID]; !seen {
				at[r.Network.ID] = len(out)
				out = append(out, NetworkNodes{Network: r.Network})
			}
			part := &out[at[r.Network.ID]]
			part.Nodes = append(part.Nodes, n.ID)
		}
		if netplan.ComputeOnManagement(network.Node(*n)) {
			management.Nodes = append(management.Nodes, n.ID)
		}
	}
	if len(management.Nodes) > 0 {
		out = append(out, management)
	}
	return out, nil
}
