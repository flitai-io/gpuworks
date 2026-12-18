package planning

import (
	"encoding/json"
	"fmt"
	"slices"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/topoparse"
)

// NVLinkIndexes is the complete, pinned GPU set shared by every role.
func (p *PDPlacement) NVLinkIndexes() []int {
	var indexes []int
	for _, shape := range p.Roles {
		for _, unit := range shape.Units {
			if len(unit.GPUIndexes) == 0 || unit.MultiNode() {
				return nil
			}
			indexes = append(indexes, unit.GPUIndexes...)
		}
	}
	slices.Sort(indexes)
	return slices.Compact(indexes)
}

func checkPDNVLink(p *PDPlacement, node *store.Node) error {
	cards := p.NVLinkIndexes()
	var topo topoparse.Topology
	if len(cards) > 1 && len(store.CardIdentsFor(node, cards)) == len(cards) && json.Unmarshal([]byte(node.TopoJSON), &topo) == nil {
		for _, clique := range topo.NVLinkCliques {
			if !slices.ContainsFunc(cards, func(i int) bool { return !slices.Contains(clique, i) }) {
				return nil
			}
		}
	}
	return pdError(messages.ErrorPDNVLinkRequired, fmt.Sprintf("pin identified GPUs in one NVLink clique on %s (cards %v)", node.DisplayName(), cards), map[string]any{"node": node.DisplayName(), "gpus": fmt.Sprint(cards)})
}

// PinNVLinkUnits turns unspecified role slots into stable, disjoint pins at
// deployment creation. Later retries must use the same exclusive group.
func (p *PDPlacement) PinNVLinkUnits(node *store.Node, held map[int]GPUAllocation) error {
	var topo topoparse.Topology
	if json.Unmarshal([]byte(node.TopoJSON), &topo) == nil {
		if p.pinNVLinkClique(node, topo.NVLinkCliques, held, false) {
			return nil
		}
		probe := *p
		if probe.pinNVLinkClique(node, topo.NVLinkCliques, nil, true) {
			return pdError(messages.ErrorPDNVLinkOccupied, "not enough free GPUs in an NVLink clique on "+node.DisplayName(), map[string]any{"node": node.DisplayName()})
		}
	}
	return checkPDNVLink(p, node)
}

func (p *PDPlacement) pinNVLinkClique(node *store.Node, cliques [][]int, held map[int]GPUAllocation, ignoreUsage bool) bool {
	mode, _ := pdmode.Lookup(p.Mode)
	for _, clique := range cliques {
		available := map[int]bool{}
		for _, idx := range clique {
			g, ok := node.GPUByIndex(idx)
			available[idx] = ok && g.CanTakeWork() && g.UUID != "" && (ignoreUsage || (!g.HeldOutsidePlatform() && len(held[idx].Instances) == 0))
		}
		candidate := make(map[string]PDRole, len(p.Roles))
		valid := true
		for _, role := range mode.Roles {
			shape := p.Roles[role]
			shape.Units = slices.Clone(shape.Units)
			for _, unit := range shape.Units {
				for _, idx := range unit.GPUIndexes {
					if !available[idx] {
						valid = false
					}
					delete(available, idx)
				}
			}
			candidate[role] = shape
		}
		for _, role := range mode.Roles {
			shape := candidate[role]
			for j, u := range shape.Units {
				if len(u.GPUIndexes) > 0 {
					continue
				}
				need := p.RankGPUs(role, u)
				for _, idx := range clique {
					if available[idx] {
						u.GPUIndexes = append(u.GPUIndexes, idx)
						delete(available, idx)
						if len(u.GPUIndexes) == need {
							break
						}
					}
				}
				if len(u.GPUIndexes) != need {
					valid = false
				}
				shape.Units[j] = u
			}
		}
		if valid {
			p.Roles = candidate
			return true
		}
	}
	return false
}
