package store

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
)

func p800NodeCards(splitCount int) []proto.GPUInfo {
	pfs := []string{
		"0000:03:00.0", "0000:05:00.0", "0000:63:00.0", "0000:65:00.0",
		"0000:83:00.0", "0000:85:00.0", "0000:a3:00.0", "0000:a5:00.0",
	}
	cards := make([]proto.GPUInfo, 0, len(pfs)+splitCount)
	for i, bdf := range pfs {
		card := proto.GPUInfo{
			Index:            i,
			UUID:             fmt.Sprintf("XPU-PF-%d", i),
			Name:             "P800 OAM",
			Vendor:           accelerator.VendorKunlunxin,
			ArchID:           "kl3",
			PCIeBDF:          bdf,
			MemoryTotalBytes: 96 << 30,
			Healthy:          true,
		}
		if splitCount > 0 && i == len(pfs)-1 {
			card.Ownership = accelerator.CardHeldElsewhere
			card.Healthy = false
		}
		cards = append(cards, card)
	}
	if splitCount > 0 {
		pf := pfs[len(pfs)-1]
		vfMem := int64(96<<30) / int64(splitCount)
		for j := 1; j <= splitCount; j++ {
			cards = append(cards, proto.GPUInfo{
				Index:               len(pfs) - 1 + j,
				UUID:                fmt.Sprintf("XPU-VF-%d", j),
				Name:                "P800 VF",
				Vendor:              accelerator.VendorKunlunxin,
				ArchID:              "kl3",
				PCIeBDF:             fmt.Sprintf("0000:a5:00.%d", j),
				PhysicalFunctionBDF: pf,
				MemoryTotalBytes:    vfMem,
				Healthy:             true,
			})
		}
	}
	return cards
}

func TestOwnedCardCountDeduplicatesSRIOVVFs(t *testing.T) {
	tests := []struct {
		name string
		gpus []proto.GPUInfo
		want int
	}{
		{
			name: "8 whole PFs",
			gpus: p800NodeCards(0),
			want: 8,
		},
		{
			name: "1 PF split into 4 VFs plus 7 whole PFs",
			gpus: p800NodeCards(4),
			want: 8,
		},
		{
			name: "1 PF split into 2 VFs plus 7 whole PFs",
			gpus: p800NodeCards(2),
			want: 8,
		},
		{
			name: "held-elsewhere PF with partial usable VFs",
			gpus: func() []proto.GPUInfo {
				cards := p800NodeCards(4)
				cards[8].Ownership = accelerator.CardPassedThrough
				cards[9].Ownership = accelerator.CardHeldElsewhere
				return cards
			}(),
			want: 8,
		},
		{
			name: "held-elsewhere PF with zero usable VFs",
			gpus: func() []proto.GPUInfo {
				cards := p800NodeCards(4)
				for i := 8; i < len(cards); i++ {
					cards[i].Ownership = accelerator.CardPassedThrough
				}
				return cards
			}(),
			want: 7,
		},
		{
			name: "both PF and its VFs reported usable never double-count",
			gpus: func() []proto.GPUInfo {
				cards := p800NodeCards(4)
				cards[7].Ownership = accelerator.CardOwnedByNode
				cards[7].PCIeBDF = "00000000:A5:00.0"
				return cards
			}(),
			want: 8,
		},
		{
			name: "whole cards without BDF or UUID still count",
			gpus: []proto.GPUInfo{
				{Index: 0, Vendor: "nvidia", Healthy: true},
				{Index: 1, Vendor: "nvidia", Healthy: true},
			},
			want: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ownedCardCount(tc.gpus); got != tc.want {
				t.Fatalf("ownedCardCount() = %d, want %d", got, tc.want)
			}
			rows := make([]GPU, len(tc.gpus))
			for i, g := range tc.gpus {
				rows[i] = newCardRow(1, cardIdent(g), g)
			}
			if got := OwnedPhysicalCardCount(rows); got != tc.want {
				t.Fatalf("OwnedPhysicalCardCount() = %d, want %d", got, tc.want)
			}
		})
	}
}

type recordingCardHolder struct {
	mu   sync.Mutex
	last map[uint]NodeHoldFacts
}

func (h *recordingCardHolder) Source() SchedulingSource { return "cap_obs" }

func (h *recordingCardHolder) Hold(f NodeHoldFacts) NodeHold {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last == nil {
		h.last = make(map[uint]NodeHoldFacts)
	}
	h.last[f.ID] = f
	return NodeHold{}
}

func (h *recordingCardHolder) facts(id uint) NodeHoldFacts {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last[id]
}

func TestFleetCapacityAndNodeHoldFactsStableAcrossVFPoolTransitions(t *testing.T) {
	st := newTestStore(t)
	holder := &recordingCardHolder{}
	if err := st.AddSchedulingHolder(holder); err != nil {
		t.Fatal(err)
	}
	guard := &capGuard{max: 100}
	st.AddNodeEnrollmentGuard(guard.guard)

	nodeA, err := st.RegisterNode("p800-a", HashToken("p800-a"), "p800-a")
	if err != nil {
		t.Fatal(err)
	}
	nodeB, err := st.RegisterNode("p800-b", HashToken("p800-b"), "p800-b")
	if err != nil {
		t.Fatal(err)
	}

	ok := true
	report := func(uuid string, split int) {
		t.Helper()
		err := st.UpdateNodeStatus(uuid, proto.NodeStatus{
			GPUProbeOK: &ok,
			Sys: proto.SysInfo{
				Hostname:      uuid,
				OS:            "linux",
				Arch:          "amd64",
				GPUVendor:     accelerator.VendorKunlunxin,
				RuntimeDriver: accelerator.RuntimeDocker,
			},
			GPUs: p800NodeCards(split),
		})
		if err != nil {
			t.Fatalf("UpdateNodeStatus(%s, split=%d): %v", uuid, split, err)
		}
	}

	report("p800-b", 0)

	steps := []struct {
		name           string
		splitA         int
		wantOwnedRowsA int
		wantTotalRowsA int
	}{
		{name: "initial whole", splitA: 0, wantOwnedRowsA: 8, wantTotalRowsA: 8},
		{name: "split 1 PF into 4 VFs", splitA: 4, wantOwnedRowsA: 11, wantTotalRowsA: 12},
		{name: "restore to whole", splitA: 0, wantOwnedRowsA: 8, wantTotalRowsA: 8},
		{name: "split 1 PF into 2 VFs", splitA: 2, wantOwnedRowsA: 9, wantTotalRowsA: 10},
		{name: "restore again", splitA: 0, wantOwnedRowsA: 8, wantTotalRowsA: 8},
	}

	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			report("p800-a", step.splitA)

			gotA, err := st.NodeWithGPUs("p800-a")
			if err != nil {
				t.Fatal(err)
			}
			if gotA.GPUCount != 8 {
				t.Fatalf("p800-a GPUCount = %d, want 8", gotA.GPUCount)
			}
			if len(gotA.GPUs) != step.wantTotalRowsA || len(gotA.OwnedGPUs()) != step.wantOwnedRowsA {
				t.Fatalf("p800-a rows=%d owned=%d, want rows=%d owned=%d",
					len(gotA.GPUs), len(gotA.OwnedGPUs()), step.wantTotalRowsA, step.wantOwnedRowsA)
			}

			if factsA := holder.facts(nodeA.ID); factsA.OwnedCards != 8 {
				t.Fatalf("p800-a NodeHoldFacts.OwnedCards = %d, want 8", factsA.OwnedCards)
			}
			if factsB := holder.facts(nodeB.ID); factsB.OwnedCards != 8 {
				t.Fatalf("p800-b NodeHoldFacts.OwnedCards = %d, want 8", factsB.OwnedCards)
			}

			fleet, err := st.NodeFleet(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(fleet) != 2 || fleet[0].OwnedCards != 8 || fleet[1].OwnedCards != 8 {
				t.Fatalf("NodeFleet = %+v, want both nodes OwnedCards=8", fleet)
			}

			capNow, err := fleetCapacity(st.reader())
			if err != nil {
				t.Fatal(err)
			}
			wantCap := FleetCapacity{Nodes: 2, NodesWithCards: 2, OwnedCards: 16}
			if capNow != wantCap {
				t.Fatalf("fleetCapacity = %+v, want %+v", capNow, wantCap)
			}
		})
	}

	// Verify enrollment guard sees 16 owned cards (not 19) while 1 PF is split into 4 VFs.
	report("p800-a", 4)
	if _, _, err := st.CreateNodePending("p800-c"); err != nil {
		t.Fatal(err)
	}
	if got := *guard.last.Load(); got != (FleetCapacity{Nodes: 2, NodesWithCards: 2, OwnedCards: 16}) {
		t.Fatalf("enrollment guard FleetCapacity = %+v, want Nodes=2 NodesWithCards=2 OwnedCards=16", got)
	}
}
