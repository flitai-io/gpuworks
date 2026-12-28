package app

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/agent/engine"
	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestCardsHeldByComputeContainersAreThePlatformsOwn(t *testing.T) {
	n := occupancyNode(t, twoOwnedCards(), []gpu.ComputeProcess{{PID: 7001, Name: "python3", PCIeBDF: "0000:3f:00.0"}}, nil)
	n.cards.heldCards = func() engine.HeldCards { return engine.HeldCards{} }
	ident := accelerator.CardIdent("GPU-3f", "0000:3f:00.0")
	held := []string{ident}
	n.cardWork().occupancy.setComputeContainerCards(func() ([]string, []int) { return held, nil })
	cards := twoOwnedCards()
	n.CardHealthFindings(context.Background(), cards, true)
	for _, card := range cards {
		if len(card.ForeignProcesses) != 0 {
			t.Fatalf("a compute container's card %s = %+v", card.PCIeBDF, card.ForeignProcesses)
		}
	}
	if ours, partitions, known := n.cardWork().cardsInUse(); !known || ours[ident] != 1 || partitions[ident] {
		t.Fatalf("cardsInUse = %v %v %v", ours, partitions, known)
	}
	// By index, for a body without identities.
	n.cardWork().occupancy.setComputeContainerCards(func() ([]string, []int) { return nil, []int{0} })
	if ours, _, known := n.cardWork().cardsInUse(); !known || ours[ident] != 1 {
		t.Fatalf("cardsInUse = %v known=%v", ours, known)
	}
	// Released: the process is somebody else's again.
	n.cardWork().occupancy.setComputeContainerCards(func() ([]string, []int) { return nil, nil })
	cards = twoOwnedCards()
	n.CardHealthFindings(context.Background(), cards, true)
	if len(cards[0].ForeignProcesses) != 1 {
		t.Fatalf("released card = %+v", cards[0].ForeignProcesses)
	}
}

func TestComputeContainerStatusReportsThrottleOnlyPullProgress(t *testing.T) {
	now := time.Unix(1000, 0)
	gate := newProgressGate()
	gate.now = func() time.Time { return now }
	var sent []string
	report := computeContainerStatusReporter(gate, func(typ string, d any) {
		if typ != proto.TStatusComputeContainer {
			t.Fatalf("type = %s", typ)
		}
		sent = append(sent, d.(proto.ComputeContainerStatus).State)
	})
	pulling := proto.ComputeContainerStatus{ID: "cc-0123456789ab", State: proto.ComputeContainerPulling}
	report(pulling)
	report(pulling)
	if len(sent) != 1 {
		t.Fatalf("progress within the interval went out at once: %v", sent)
	}
	// A new state goes at once, after the progress held back.
	report(proto.ComputeContainerStatus{ID: "cc-0123456789ab", State: proto.ComputeContainerRunning})
	if len(sent) != 3 || sent[1] != proto.ComputeContainerPulling || sent[2] != proto.ComputeContainerRunning {
		t.Fatalf("sent = %v", sent)
	}
}

func TestNoComputeContainersWithoutARuntime(t *testing.T) {
	a := &Agent{}
	if m := a.startComputeContainers(slog.New(slog.DiscardHandler), computeContainerNode{}); m != nil {
		t.Fatal("a manager without a container runtime")
	}
}

func TestDirectoriesBoundByComputeContainersKeepTheirStorage(t *testing.T) {
	compute := &computeContainerDirs{}
	none := func() *engine.Engine { return nil }
	busy := mountBusy(none, compute)
	users := storageUsers(none, func() *nodeModels { return &nodeModels{} }, compute)
	runtime := &storageRuntime{users: users}
	if busy("/mnt/a") || runtime.inUse(0, "/mnt/a") {
		t.Fatal("in use without compute containers")
	}
	compute.set(func(running bool) []string {
		if running {
			return []string{"/mnt/a/volumes/x"}
		}
		return []string{"/mnt/a/volumes/x", "/mnt/b/volumes/stopped"}
	})
	if !busy("/mnt/a") || busy("/mnt/b") || busy("/mnt/ab") {
		t.Fatal("a running container's mount, and only it, keeps a storage mounted")
	}
	if !runtime.inUse(0, "/mnt/a") || !runtime.inUse(0, "/mnt/b") || runtime.inUse(0, "/mnt/c") {
		t.Fatal("every container's mount keeps a hung storage from being forced off")
	}
}
