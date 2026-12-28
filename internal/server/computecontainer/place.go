package computecontainer

import (
	"cmp"
	"slices"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Node is a node a compute container could go to.
type Node struct {
	ccrow.Node
	// Capable: connected, with an agent that runs compute containers.
	Capable bool
}

// Why a node cannot take a compute container.
const (
	NodeClosed      = "closed"      // the site did not open it
	NodeOffline     = "offline"     // not connected
	NodeAgent       = "agent"       // its agent or runtime runs no compute containers
	NodeBatch       = "batch"       // a batch system hands out its cards
	NodeCordoned    = "cordoned"    // an operator keeps new work off it
	NodeStorage     = "storage"     // a storage or model is not there
	NodeCards       = "cards"       // it has too few such cards, free or not
	NodeUnmeasured  = "unmeasured"  // its CPU or memory is unknown
	NodeCardsNamed  = "cards_named" // it has no card of a named index
	NodeNotSelected = "not_selected"
)

// nodeReasons orders them from the farthest to the closest to a yes.
var nodeReasons = []string{NodeNotSelected, NodeClosed, NodeOffline, NodeAgent, NodeBatch, NodeCordoned, NodeStorage, NodeCards, NodeCardsNamed, NodeUnmeasured}

// Size is the CPU and memory a compute container of count cards gets on a node: each
// card brings an equal share of what the site does not reserve. Without cards
// it is the policy's fixed size. ok is false when the node's size is unknown.
func Size(p ccrow.Policy, node Node, count int) (cpuMillis, memoryBytes, shmBytes int64, ok bool) {
	if count == 0 {
		return p.CPUOnlyMillis, p.CPUOnlyMemoryBytes, p.CPUOnlyMemoryBytes / 2, true
	}
	cards := int64(len(node.Cards))
	if cards == 0 || node.CPUMillis <= 0 || node.MemoryBytes <= 0 {
		return 0, 0, 0, false
	}
	usable := int64(100 - p.ReservePercent)
	// Divide before multiplying by the count, so that the shares of all the
	// cards never add up to more than the node has.
	cpuMillis = node.CPUMillis * usable / 100 / cards * int64(count)
	memoryBytes = node.MemoryBytes / 100 * usable / cards * int64(count)
	return cpuMillis, memoryBytes, memoryBytes / 2, cpuMillis > 0 && memoryBytes > 0
}

// refuse says why node can never take want as it is set up now, "" when it
// can, at once or after a wait. mounts reports whether the storages and
// models the compute container mounts are there.
func refuse(p ccrow.Policy, node Node, want ccrow.Want, mounts func(uint) bool) string {
	switch {
	case want.NodeID != 0 && want.NodeID != node.ID:
		return NodeNotSelected
	case !p.Opens(node.UUID, node.Labels):
		return NodeClosed
	case !node.Online:
		return NodeOffline
	case !node.Capable:
		return NodeAgent
	case node.Batch:
		return NodeBatch
	case !node.Schedulable:
		return NodeCordoned
	case !mounts(node.ID):
		return NodeStorage
	}
	matching := 0
	for _, c := range node.Cards {
		if want.Matches(c.Vendor, c.Model) {
			matching++
		}
	}
	if matching < want.Count {
		return NodeCards
	}
	for _, index := range want.Indexes {
		if !slices.ContainsFunc(node.Cards, func(c ccrow.NodeCard) bool { return c.Index == index && want.Matches(c.Vendor, c.Model) }) {
			return NodeCardsNamed
		}
	}
	if _, _, _, ok := Size(p, node, want.Count); !ok {
		return NodeUnmeasured
	}
	return ""
}

func freeCards(node Node, want ccrow.Want) int {
	n := 0
	for _, c := range node.Cards {
		if c.Free && want.Matches(c.Vendor, c.Model) {
			n++
		}
	}
	return n
}

// Candidates are the nodes that may take want, best first, and why each other
// node may not. Nodes that seem to have the cards now come first; among them,
// first the ones that hold the image, then the ones left with the fewest free
// cards, so that whole nodes stay whole for bigger requests. Among nodes that
// have to be waited for, the one closest to having the cards comes first. free
// reports whether the first one seems to have them now.
func Candidates(p ccrow.Policy, nodes []Node, want ccrow.Want, mounts func(uint) bool, hasImage map[uint]bool) (list []ccrow.Candidate, refused map[uint]string, free bool) {
	refused = map[uint]string{}
	type ranked struct {
		node Node
		free int
	}
	var able []ranked
	for _, n := range nodes {
		if why := refuse(p, n, want, mounts); why != "" {
			refused[n.ID] = why
			continue
		}
		able = append(able, ranked{n, freeCards(n, want)})
	}
	slices.SortStableFunc(able, func(a, b ranked) int {
		aNow, bNow := a.free >= want.Count, b.free >= want.Count
		if aNow != bNow {
			if aNow {
				return -1
			}
			return 1
		}
		if !aNow {
			return cmp.Or(cmp.Compare(b.free, a.free), cmp.Compare(a.node.ID, b.node.ID))
		}
		if hasImage[a.node.ID] != hasImage[b.node.ID] {
			if hasImage[a.node.ID] {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.free, b.free), cmp.Compare(a.node.ID, b.node.ID))
	})
	out := make([]ccrow.Candidate, 0, len(able))
	for _, r := range able {
		cpu, memory, shm, _ := Size(p, r.node, want.Count)
		out = append(out, ccrow.Candidate{NodeID: r.node.ID, CPUMillis: cpu, MemoryBytes: memory, ShmBytes: shm})
	}
	return out, refused, len(able) > 0 && able[0].free >= want.Count
}
