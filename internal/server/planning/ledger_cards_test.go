package planning

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/server/store"
)

// A card a compute container holds is wholly allocated wherever something is
// placed, and the card views name its holder.
func TestHeldCardsAreWhollyAllocated(t *testing.T) {
	node := &store.Node{ID: 1, GPUs: []store.GPU{{Index: 0, MemoryTotal: 100}, {Index: 1, MemoryTotal: 100}}}
	claims := map[uint]map[int]string{1: {1: "cc-000000000001"}}

	allocations := GPUAllocations(fakeLedgerReader{claims: claims}, node)
	held := allocations[1]
	if !held.WholeGPUAllocated || held.AllocatedBytes != 100 || held.ComputeContainer != "cc-000000000001" {
		t.Fatalf("held card = %+v", held)
	}
	if free := allocations[0]; free.WholeGPUAllocated || free.AllocatedBytes != 0 {
		t.Fatalf("free card = %+v", free)
	}

	cards, err := NodeCards(fakeLedgerReader{claims: claims}, node)
	if err != nil {
		t.Fatal(err)
	}
	if got := []CardState{cards[0].State(true), cards[1].State(true)}; got[0] != CardFree || got[1] != CardComputeContainer || cards[1].ComputeContainer != "cc-000000000001" {
		t.Fatalf("states = %v", got)
	}

	taken, err := HeldGPUs(fakeHeldGPUsReader{claims: claims}, "")
	if err != nil || !taken[1][1] || taken[1][0] {
		t.Fatalf("held = %v, %v", taken, err)
	}
}
