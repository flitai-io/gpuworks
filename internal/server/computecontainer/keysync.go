package computecontainer

import (
	"context"
	"maps"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// keySync keeps the keys inside running containers those of the people who may
// log in. Run owns it, so it has no lock.
type keySync struct {
	// administrators are the administrators' keys as last sent, by tenant.
	// Comparing them covers every way they change: a key, a role, an account
	// that was disabled. nil until the first look, which sends nothing: nodes
	// read the present keys with their full state.
	administrators map[uint][]string
}

// userChanged sends the containers of an account again after its keys changed.
func (s *Service) userChanged(ctx context.Context, tenantID, userID uint) {
	list, _, err := s.InTenant(tenantID).ComputeContainers(ccrow.Filter{UserID: userID})
	if err != nil {
		s.warn(ctx, "read the compute containers whose SSH keys changed", err, "user", userID)
		return
	}
	s.resend(ctx, list)
}

// administratorsChanged sends the containers again that administrators whose
// keys changed since the last look may log in to.
func (s *Service) administratorsChanged(ctx context.Context, k *keySync) {
	keys, err := s.Store.AdministratorSSHKeysAcrossTenants()
	if err != nil {
		s.warn(ctx, "read the administrators' SSH keys", err)
		return
	}
	now := make(map[uint][]string, len(keys))
	for tenant, list := range keys {
		now[tenant] = lines(list)
	}
	before := k.administrators
	if before != nil && maps.EqualFunc(before, now, slices.Equal) {
		return
	}
	if before != nil {
		running, err := s.Store.RunningComputeContainersAcrossTenants()
		if err != nil {
			s.warn(ctx, "read the running compute containers", err)
			return // looked at again with the next pass
		}
		if slices.Equal(before[siteWide], now[siteWide]) {
			running = slices.DeleteFunc(running, func(cc ccrow.ComputeContainer) bool {
				return slices.Equal(before[cc.TenantID], now[cc.TenantID])
			})
		}
		s.resend(ctx, running)
	}
	k.administrators = now
}

// resend sends the nodes of list their containers again, each node once
// however many it runs. A node that is away reads them with its full state.
func (s *Service) resend(ctx context.Context, list []ccrow.ComputeContainer) {
	seen := map[uint]bool{}
	for _, cc := range list {
		if placed(cc) {
			seen[cc.NodeID] = true
		}
	}
	names, err := s.Store.ComputeContainerNodeNames(slices.Collect(maps.Keys(seen)))
	if err != nil {
		s.warn(ctx, "name the nodes of compute containers", err)
		return
	}
	for id, node := range names {
		if ctx.Err() != nil {
			return
		}
		if !s.Nodes.HasCap(node.UUID, proto.CapComputeContainers) {
			continue
		}
		bodies, _, err := s.NodeState(id)
		if err == nil {
			err = s.Nodes.PushToNode(node.UUID, proto.StateUpdate{ComputeContainers: bodies})
		}
		s.warn(ctx, "send a node its compute containers again", err, "node", node.Name)
	}
}
