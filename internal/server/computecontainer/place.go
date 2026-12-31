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
	// Privileged: its agent also runs privileged ones.
	Privileged bool
	// HostNetwork: it also runs those on the node's own network.
	HostNetwork bool
}

// Why a node cannot take a compute container.
const (
	NodeClosed      = "closed"      // the site did not open it, to privileged ones if it is one
	NodeSame        = "same"        // it is there already
	NodeOffline     = "offline"     // not connected
	NodeAgent       = "agent"       // its agent or runtime runs no compute containers
	NodeBatch       = "batch"       // a batch system hands out its cards
	NodeCordoned    = "cordoned"    // an operator keeps new work off it
	NodeImage       = "image"       // it does not hold the saved image
	NodeStorage     = "storage"     // a storage or model is not there
	NodeCards       = "cards"       // it has too few such cards, free or not
	NodeUnmeasured  = "unmeasured"  // its CPU or memory is unknown
	NodeSizeLimit   = "size_limit"  // the size asked for passes the site's maximum
	NodeMemory      = "memory"      // it has less memory than the size asked for
	NodeCardsNamed  = "cards_named" // it has no card of a named index
	NodeNotSelected = "not_selected"
	NodeStorageFull = "storage_full" // the data volume's storage is down to its reserve
)

// nodeReasons orders them from the farthest to the closest to a yes.
var nodeReasons = []string{NodeNotSelected, NodeClosed, NodeSame, NodeImage, NodeOffline, NodeAgent, NodeBatch, NodeCordoned, NodeStorage, NodeCards, NodeCardsNamed, NodeUnmeasured, NodeSizeLimit, NodeMemory, NodeStorageFull}

// Files says of a node, by ID, what a compute container's files need of it; nil
// needs nothing.
type Files struct {
	// There: the storages and models it mounts are there.
	There func(uint) bool
	// Room: the storage of its data volume has free space left.
	Room func(uint) bool
}

// refuse says why node can never take want as it is set up now, "" when it
// can, at once or after a wait.
func refuse(p ccrow.Policy, node Node, want ccrow.Want, files Files) string {
	switch {
	case want.NodeID != 0 && want.NodeID != node.ID:
		return NodeNotSelected
	case want.Privileged && !p.Privileged.Has(node.UUID, node.Labels), !want.Machine && !p.Opens(node.UUID, node.Labels):
		return NodeClosed
	case !node.Online:
		return NodeOffline
	case !node.Capable, want.Privileged && !node.Privileged, want.Set && !node.HostNetwork:
		return NodeAgent
	case node.Batch:
		return NodeBatch
	case !node.Schedulable:
		return NodeCordoned
	case files.There != nil && !files.There(node.ID):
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
	if _, why := size(p, node, want); why != "" {
		return why
	}
	if files.Room != nil && !files.Room(node.ID) {
		return NodeStorageFull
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
func Candidates(p ccrow.Policy, nodes []Node, want ccrow.Want, files Files, hasImage map[uint]bool) (list []ccrow.Candidate, refused map[uint]string, free bool) {
	refused = map[uint]string{}
	type ranked struct {
		node Node
		free int
	}
	var able []ranked
	for _, n := range nodes {
		if why := refuse(p, n, want, files); why != "" {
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
		got, _ := size(p, r.node, want)
		out = append(out, ccrow.Candidate{NodeID: r.node.ID, CPUMillis: got.CPUMillis, MemoryBytes: got.MemoryBytes,
			ShmBytes: got.MemoryBytes / 2, NodeMemoryBytes: usable(p, r.node).MemoryBytes})
	}
	return out, refused, len(able) > 0 && able[0].free >= want.Count
}
