package app

import (
	"context"
	"log/slog"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/agent/engine"
	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// A job run's process on its card is the platform's, not somebody else's:
// the card the run holds is read as this agent's own, as an instance's is,
// so it is not reported as used outside the platform, and the runtime check
// leaves it alone (it asks cardsInUse). Once the run lets the card go, a
// process still there is foreign again.
func TestAJobRunsCardIsTheAgentsOwn(t *testing.T) {
	job := gpu.ComputeProcess{PID: 5150, Name: "gpu_burn", PCIeBDF: "00000000:40:00.0", MemoryBytes: 70 << 30}
	n := occupancyNode(t, twoOwnedCards(), []gpu.ComputeProcess{job}, nil)
	held := []string{accelerator.CardIdent("GPU-40", "0000:40:00.0")}
	n.occupancy.setJobCards(func() ([]string, []int) { return held, nil })

	cards := twoOwnedCards()
	n.CardHealthFindings(context.Background(), cards, true)
	if len(cards[1].ForeignProcesses) != 0 {
		t.Fatalf("the job's card = %+v, want no foreign use", cards[1].ForeignProcesses)
	}
	ours, _, known := n.cardsInUse()
	if !known || ours[held[0]] != 1 {
		t.Fatalf("cards in use = %v (known %v), want the job's card", ours, known)
	}

	// By device index when the run's cards came without identities: named
	// through the last probe, unknown until a probe named the index.
	fresh := occupancyNode(t, twoOwnedCards(), nil, nil)
	fresh.occupancy.setJobCards(func() ([]string, []int) { return nil, []int{0} })
	if _, _, known := fresh.cardsInUse(); known {
		t.Fatal("an index no probe has named reads as known")
	}
	n.occupancy.setJobCards(func() ([]string, []int) { return nil, []int{0} })
	n.occupancy.learnCards(twoOwnedCards())
	if ours, _, known := n.cardsInUse(); !known || ours[accelerator.CardIdent("GPU-3f", "0000:3f:00.0")] != 1 {
		t.Fatalf("cards in use = %v %v", ours, known)
	}

	// The run lets its card go: the process there is somebody else's.
	n.occupancy.setJobCards(nil)
	cards = twoOwnedCards()
	n.CardHealthFindings(context.Background(), cards, true)
	if got := cards[1].ForeignProcesses; len(got) != 1 || got[0].PID != 5150 {
		t.Fatalf("after the run = %+v, want the process foreign", got)
	}
}

// The composition root's readers: none without apps, the manager's
// otherwise; the device grant is the engine's, none without an engine.
func TestAppJobWiring(t *testing.T) {
	if appJobCards(nil) != nil {
		t.Fatal("a node without apps reads job cards")
	}
	m := apps.New(apps.Config{Driver: func() runtime.Driver { return nil }})
	defer m.Close()
	read := appJobCards(m)
	if idents, indexes := read(); len(idents)+len(indexes) != 0 {
		t.Fatalf("an idle manager holds %v %v", idents, indexes)
	}
	if engineDeviceGrants(nil) != nil {
		t.Fatal("a node without an engine grants devices")
	}
	e := engine.New(nil, nil, slog.New(slog.DiscardHandler), t.TempDir())
	if engineDeviceGrants(e) == nil {
		t.Fatal("a node with an engine grants no devices")
	}
	if !slices.Contains(m.Capabilities(), proto.CapApps) || slices.Contains(m.Capabilities(), proto.CapAppJobs) {
		t.Fatalf("a manager without device grants offers %v", m.Capabilities())
	}
}
