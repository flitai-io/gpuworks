package computecontainer

import (
	"cmp"
	"context"
	"slices"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Offers are the kinds of card a caller can ask for now, with the nodes that
// have them for whoever wants to pick cards by hand. Only nodes that could
// take a compute container count, by the rule a start uses.
func (s *Service) Offers(ctx context.Context, c Caller) (dto.ComputeContainerOffers, error) {
	nodes, err := s.fleet.read(ctx)
	if err != nil {
		return dto.ComputeContainerOffers{}, err
	}
	waiting, err := s.Store.WaitingComputeContainersAcrossTenants()
	if err != nil {
		return dto.ComputeContainerOffers{}, err
	}
	p := s.Store.ComputeContainerPolicy()
	var privileged *dto.ComputeContainerPrivilegedOffers
	if c.PlatformAdmin && c.TenantID == auth.DefaultTenantID {
		privileged = &dto.ComputeContainerPrivilegedOffers{HostAccess: s.HostAccess(), Items: []dto.ComputeContainerOffer{}}
		if privileged.HostAccess {
			privileged.Items, privileged.UsableNodes = offers(p, nodes, waiting, true)
		}
	}
	items, usable := offers(p, nodes, waiting, false)
	return dto.ComputeContainerOffers{Privileged: privileged, Items: items, UsableNodes: usable, PublicPorts: p.PublicPorts, MaxKeepHours: p.MaxKeepHours,
		VolumeHardLimit: p.VolumeHardLimit, VolumeLimitBytes: p.VolumeLimitBytes, Images: officialImages,
		CPUOnly: showSize(defaultSize(p, 0, 0)), MaxCPUOnly: showSize(maxSize(p, defaultSize(p, 0, 0)))}, nil
}

// offers also counts the nodes that could take a compute container, with cards
// or without; machine is for a privileged one, which has the node whole.
func offers(p ccrow.Policy, nodes []Node, waiting []ccrow.ComputeContainer, machine bool) (items []dto.ComputeContainerOffer, usableNodes int) {
	type kind struct{ vendor, model string }
	byKind := map[kind]*dto.ComputeContainerOffer{}
	for _, n := range nodes {
		onNode := map[kind]*dto.ComputeContainerOfferNode{}
		if refuse(p, n, ccrow.Want{Machine: machine}, Files{}) != "" {
			continue
		}
		usableNodes++
		for _, c := range n.Cards {
			k := kind{c.Vendor, c.Model}
			if byKind[k] == nil {
				normal := defaultSize(p, 1, c.MemoryBytes)
				byKind[k] = &dto.ComputeContainerOffer{Vendor: c.Vendor, Model: c.Model, MemoryBytes: c.MemoryBytes,
					PerGPU: showSize(normal), MaxPerGPU: showSize(maxSize(p, normal))}
			}
			if onNode[k] == nil {
				onNode[k] = &dto.ComputeContainerOfferNode{UUID: n.UUID, Name: n.Name,
					GPUsByMemory: int(usable(p, n).MemoryBytes / byKind[k].PerGPU.MemoryBytes)}
			}
			onNode[k].GPUs = append(onNode[k].GPUs, dto.ComputeContainerOfferCard{Index: c.Index, Free: c.Free})
		}
		for k, node := range onNode {
			free := 0
			for _, c := range node.GPUs {
				if c.Free {
					free++
				}
			}
			o := byKind[k]
			o.Total, o.Free = o.Total+len(node.GPUs), o.Free+free
			o.MaxOnOneNode, o.MaxFreeOnOneNode = max(o.MaxOnOneNode, len(node.GPUs)), max(o.MaxFreeOnOneNode, free)
			o.Nodes = append(o.Nodes, *node)
		}
	}
	out := make([]dto.ComputeContainerOffer, 0, len(byKind))
	for _, o := range byKind {
		for _, w := range waiting {
			if w.Want.Count > 0 && w.Want.Matches(o.Vendor, o.Model) {
				o.Waiting++
			}
		}
		slices.SortFunc(o.Nodes, func(a, b dto.ComputeContainerOfferNode) int {
			return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.UUID, b.UUID))
		})
		out = append(out, *o)
	}
	slices.SortFunc(out, func(a, b dto.ComputeContainerOffer) int {
		return cmp.Or(cmp.Compare(a.Vendor, b.Vendor), cmp.Compare(a.Model, b.Model))
	})
	return out, usableNodes
}
