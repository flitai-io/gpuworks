package planning

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/server/store"
)

func vendorNode(uuid, vendor string, cards ...store.GPU) *store.Node {
	return &store.Node{UUID: uuid, Name: uuid, GPUVendor: vendor, GPUs: cards}
}

func nvidiaCard(cc string) store.GPU {
	return store.GPU{Name: "card", Vendor: "nvidia", ComputeCapability: cc}
}

// A replica whose ranks span GPU vendors can never form one collective
// group (GWKS-590): the first rank off rank 0's vendor is named.
func TestReplicaVendorMismatchNamesTheFirstRankOffRankZero(t *testing.T) {
	nodes := []*store.Node{
		vendorNode("ppu", "PPU", store.GPU{Name: "PPU-ZW810E", Vendor: "ppu"}),
		vendorNode("h20", "nvidia", nvidiaCard("9.0")),
		vendorNode("3090", "NVIDIA", nvidiaCard("8.6")),
	}
	got := ReplicaVendorMismatch(nodes)
	if got == nil || got.Rank != 1 || got.Node != nodes[1] || got.Got != "nvidia" || got.Want != "ppu" {
		t.Fatalf("mismatch = %+v, want rank 1 nvidia against ppu", got)
	}
}

// One vendor in any spelling is no mismatch, and a node whose vendor is
// unknown is not counted as one: the platform does not know it differs.
func TestReplicaVendorMismatchIgnoresSpellingAndUnknownVendors(t *testing.T) {
	same := []*store.Node{vendorNode("a", "nvidia", nvidiaCard("9.0")), vendorNode("b", "NVIDIA", nvidiaCard("8.6"))}
	if got := ReplicaVendorMismatch(same); got != nil {
		t.Fatalf("one vendor read as a mismatch: %+v", got)
	}
	unknown := []*store.Node{vendorNode("a", "", store.GPU{Name: "card"}), vendorNode("b", "ascend", store.GPU{Name: "910B", ArchID: "910B4"}), vendorNode("c", "ascend")}
	if got := ReplicaVendorMismatch(unknown); got != nil {
		t.Fatalf("an unknown vendor read as a mismatch: %+v", got)
	}
}

// Within one vendor, the architecture is the key automatic placement groups
// by (nodeArch): H20 (hopper) with RTX 3090 (ampere) differs, two hoppers do
// not, and a node with no card that takes work has no architecture to
// compare.
func TestReplicaArchMismatchUsesThePlacementGroupKey(t *testing.T) {
	mixed := []*store.Node{vendorNode("h20", "nvidia", nvidiaCard("9.0")), vendorNode("3090", "nvidia", nvidiaCard("8.6"))}
	got := ReplicaArchMismatch(mixed)
	if got == nil || got.Rank != 1 || got.Node != mixed[1] || got.Got != "ampere" || got.Want != "hopper" {
		t.Fatalf("mismatch = %+v, want rank 1 ampere against hopper", got)
	}
	if nodeArch(mixed[0]) == nodeArch(mixed[1]) {
		t.Fatal("automatic placement would group these nodes together")
	}
	same := []*store.Node{vendorNode("a", "nvidia", nvidiaCard("9.0")), vendorNode("b", "nvidia", nvidiaCard("9.0"))}
	if got := ReplicaArchMismatch(same); got != nil {
		t.Fatalf("one architecture read as a mismatch: %+v", got)
	}
	empty := []*store.Node{vendorNode("a", "nvidia", nvidiaCard("9.0")), vendorNode("b", "nvidia")}
	if got := ReplicaArchMismatch(empty); got != nil {
		t.Fatalf("a node without cards read as a mismatch: %+v", got)
	}
}

func TestReplicaCrossesSM90(t *testing.T) {
	card := func(arch string) *store.Node {
		return vendorNode(arch, "nvidia", store.GPU{Vendor: "nvidia", ArchID: arch})
	}
	ampere, ada, hopper, blackwell := card("sm_86"), card("sm_89"), card("sm_90"), card("sm_100")
	for _, tc := range []struct {
		nodes []*store.Node
		want  bool
	}{
		{[]*store.Node{vendorNode("mixed", "nvidia", nvidiaCard("8.6"), nvidiaCard("8.9")), hopper}, true},
		{[]*store.Node{vendorNode("pascal", "nvidia", nvidiaCard("6.1")), hopper}, true},
		{[]*store.Node{vendorNode("future", "nvidia", nvidiaCard("13.0")), ampere}, true},
		{[]*store.Node{vendorNode("ascend", "ascend", store.GPU{Vendor: "ascend", ComputeCapability: "9.0"}), ampere}, false},
		{[]*store.Node{vendorNode("drained", "nvidia", store.GPU{Vendor: "nvidia", ComputeCapability: "8.0", SchedulingStopped: true}), hopper}, false},
		{[]*store.Node{ampere, hopper}, true}, {[]*store.Node{hopper, ampere}, true},
		{[]*store.Node{ada, ampere, blackwell}, true}, {[]*store.Node{ampere, ada}, false},
		{[]*store.Node{hopper, blackwell}, false}, {[]*store.Node{nil, card(""), hopper}, false},
	} {
		if got := ReplicaCrossesSM90(tc.nodes); got != tc.want {
			t.Errorf("SM90 boundary for %v: got %v, want %v", tc.nodes, got, tc.want)
		}
	}
}
