package app

import (
	"errors"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/agent/engine"
	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/proto"
)

func partialOccupancyPIDs(card proto.GPUInfo) []int {
	pids := make([]int, len(card.ForeignProcesses))
	for i, proc := range card.ForeignProcesses {
		pids[i] = proc.PID
	}
	return pids
}

func TestPartialProcessListMergesAndLaterErrorRestates(t *testing.T) {
	n := occupancyNode(t, twoOwnedCards(), []gpu.ComputeProcess{
		{PID: 4242, Name: "trainer", PCIeBDF: "0000:3f:00.0", MemoryBytes: 8 << 30},
		{PID: 4243, Name: "worker", PCIeBDF: "0000:3f:00.0", MemoryBytes: 4 << 30},
	}, nil)
	prober := n.prober.(*occupiedProber)
	if got := partialOccupancyPIDs(readCards(n)[0]); len(got) != 2 || got[0] != 4242 || got[1] != 4243 {
		t.Fatalf("complete list pids = %v, want [4242 4243]", got)
	}

	prober.partial = true
	prober.procs = []gpu.ComputeProcess{
		{PID: 4242, Name: "trainer", PCIeBDF: "0000:3f:00.0", MemoryBytes: 8 << 30},
	}
	if got := partialOccupancyPIDs(readCards(n)[0]); len(got) != 2 || got[0] != 4242 || got[1] != 4243 {
		t.Fatalf("partial list pids = %v, want the unlisted process retained", got)
	}

	prober.procs = append(prober.procs, gpu.ComputeProcess{
		PID: 4244, Name: "eval", PCIeBDF: "0000:3f:00.0", MemoryBytes: 2 << 30,
	})
	if got := partialOccupancyPIDs(readCards(n)[0]); len(got) != 3 || got[2] != 4244 {
		t.Fatalf("partial addition pids = %v, want the new process added", got)
	}

	prober.err = errors.New("driver unavailable")
	if got := partialOccupancyPIDs(readCards(n)[0]); len(got) != 3 {
		t.Fatalf("after an error pids = %v, want the partial answer restated", got)
	}

	prober.err, prober.partial = nil, false
	prober.procs = prober.procs[:1]
	if got := partialOccupancyPIDs(readCards(n)[0]); len(got) != 1 || got[0] != 4242 {
		t.Fatalf("after a complete observation pids = %v, want [4242]", got)
	}
}

func TestPartialProcessListCannotReduceMemory(t *testing.T) {
	n := occupancyNode(t, twoOwnedCards(), []gpu.ComputeProcess{
		{PID: 4242, Name: "trainer", PCIeBDF: "0000:3f:00.0", MemoryBytes: 8 << 30},
	}, nil)
	prober := n.prober.(*occupiedProber)

	for i, step := range []struct {
		partial        bool
		reported, want int64
	}{
		{false, 8, 8},
		{true, 4, 8},
		{true, 10, 10},
		// Zero means unknown. Only a complete reading can make the amount known again.
		{true, 0, 0},
		{true, 4, 0},
		{false, 4, 4},
	} {
		prober.partial = step.partial
		prober.procs[0].MemoryBytes = step.reported << 30
		got := readCards(n)[0].ForeignProcesses
		if len(got) != 1 {
			t.Fatalf("step %d: foreign processes = %d, want 1", i, len(got))
		}
		if gotMemory := got[0].MemoryBytes; gotMemory != step.want<<30 {
			t.Fatalf("step %d: memory = %d, want %d", i, gotMemory, step.want<<30)
		}
	}
}

func TestPartialProcessListOccupiedReadingResetsReleaseRounds(t *testing.T) {
	n := occupancyNode(t, twoOwnedCards(), []gpu.ComputeProcess{
		{PID: 4242, Name: "trainer", PCIeBDF: "0000:3f:00.0"},
	}, nil)
	prober := n.prober.(*occupiedProber)
	_ = readCards(n)

	prober.procs = nil
	for i := 1; i < occupancyReleaseRounds; i++ {
		if got := len(readCards(n)[0].ForeignProcesses); got != 1 {
			t.Fatalf("complete free reading %d retained %d processes, want 1", i, got)
		}
	}

	prober.partial = true
	prober.procs = []gpu.ComputeProcess{
		{PID: 4242, Name: "trainer", PCIeBDF: "0000:3f:00.0"},
	}
	if got := len(readCards(n)[0].ForeignProcesses); got != 1 {
		t.Fatalf("partial occupied reading retained %d processes, want 1", got)
	}

	prober.partial = false
	prober.procs = nil
	for i := 1; i < occupancyReleaseRounds; i++ {
		if got := len(readCards(n)[0].ForeignProcesses); got != 1 {
			t.Fatalf("complete free reading %d after partial occupancy retained %d processes, want 1", i, got)
		}
	}
	if got := len(readCards(n)[0].ForeignProcesses); got != 0 {
		t.Fatalf("a complete free reading retained %d processes, want the card released", got)
	}
}

func TestPartialProcessListKeepsReleaseRounds(t *testing.T) {
	n := occupancyNode(t, twoOwnedCards(), []gpu.ComputeProcess{
		{PID: 4242, Name: "trainer", PCIeBDF: "0000:3f:00.0"},
	}, nil)
	prober := n.prober.(*occupiedProber)
	_ = readCards(n)
	prober.procs = nil
	for i := 1; i < occupancyReleaseRounds; i++ {
		if got := len(readCards(n)[0].ForeignProcesses); got != 1 {
			t.Fatalf("complete free reading %d retained %d processes, want 1", i, got)
		}
	}
	prober.partial = true
	for i := 0; i < 2; i++ {
		if got := len(readCards(n)[0].ForeignProcesses); got != 1 {
			t.Fatalf("partial free reading %d retained %d processes, want 1", i, got)
		}
	}
	prober.partial = false
	if got := len(readCards(n)[0].ForeignProcesses); got != 0 {
		t.Fatalf("a complete free reading retained %d processes, want the card released", got)
	}
}

func TestPartialProcessListProtectsSharedPartition(t *testing.T) {
	ident := accelerator.CardIdent("GPU-3f", "0000:3f:00.0")
	n := occupancyNode(t, twoOwnedCards(), []gpu.ComputeProcess{
		{PID: 7001, Name: "vllm", PCIeBDF: "0000:3f:00.0"},
	}, nil)
	n.cards.heldCards = func() engine.HeldCards {
		return engine.HeldCards{Idents: []string{ident}, Partitions: []string{ident}}
	}
	prober := n.prober.(*occupiedProber)
	if got := len(readCards(n)[0].ForeignProcesses); got != 0 {
		t.Fatalf("initial shared partition foreign processes = %d, want 0", got)
	}
	prober.procs = append(prober.procs, gpu.ComputeProcess{
		PID: 4242, Name: "python3", PCIeBDF: "0000:3f:00.0", MemoryBytes: 4 << 30,
	})
	if got := partialOccupancyPIDs(readCards(n)[0]); len(got) != 1 || got[0] != 4242 {
		t.Fatalf("complete shared partition pids = %v, want [4242]", got)
	}

	prober.partial = true
	prober.procs = []gpu.ComputeProcess{
		{PID: 5555, Name: "trainer", PCIeBDF: "0000:3f:00.0", MemoryBytes: 2 << 30},
	}
	got := readCards(n)[0].ForeignProcesses
	if len(got) != 2 || got[0].PID != 4242 || got[1].PID != 5555 {
		t.Fatalf("partial shared partition pids = %v, want [4242 5555]", partialOccupancyPIDs(proto.GPUInfo{ForeignProcesses: got}))
	}
	o := &n.cards.occupancy
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.byCard[ident].own[processID{7001, "vllm"}] {
		t.Fatalf("lost confirmed engine: %v", o.byCard[ident].own)
	}
	if !o.byCard[ident].shared {
		t.Fatal("partial shared partition shared flag = false, want true")
	}
}

func TestPartialProcessListAddsExternalOnIdentifiedSleepingCard(t *testing.T) {
	ident := accelerator.CardIdent("GPU-3f", "0000:3f:00.0")
	n := occupancyNode(t, twoOwnedCards(), nil, nil)
	n.cards.heldCards = func() engine.HeldCards {
		return engine.HeldCards{Idents: []string{ident}}
	}
	n.cards.sleepingCards = func() map[string]map[int]bool {
		return map[string]map[int]bool{ident: {7001: true}}
	}
	prober := n.prober.(*occupiedProber)
	prober.partial = true
	prober.procs = []gpu.ComputeProcess{
		{PID: 7001, Name: "vllm", PCIeBDF: "0000:3f:00.0"},
		{PID: 4242, Name: "python3", PCIeBDF: "0000:3f:00.0", MemoryBytes: 2 << 30},
	}
	got := readCards(n)[0].ForeignProcesses
	if len(got) != 1 || got[0].PID != 4242 {
		t.Fatalf("sleeping card partial pids = %v, want [4242]", partialOccupancyPIDs(proto.GPUInfo{ForeignProcesses: got}))
	}
	o := &n.cards.occupancy
	o.mu.Lock()
	defer o.mu.Unlock()
	if got := len(o.byCard[ident].own); got != 0 {
		t.Fatalf("partial sleeping card own engines = %d, want 0", got)
	}
	if o.byCard[ident].shared {
		t.Fatal("partial sleeping card shared flag = true, want false")
	}
}

func TestPartialProcessListAddsExternalOnUnheldCard(t *testing.T) {
	n := occupancyNode(t, twoOwnedCards(), nil, nil)
	prober := n.prober.(*occupiedProber)
	prober.partial = true
	prober.procs = []gpu.ComputeProcess{
		{PID: 4242, Name: "python3", PCIeBDF: "0000:3f:00.0", MemoryBytes: 2 << 30},
		{PID: 4242, Name: "python3", PCIeBDF: "0000:3f:00.0", MemoryBytes: 2 << 30},
	}
	got := readCards(n)[0].ForeignProcesses
	if len(got) != 1 || got[0].PID != 4242 || got[0].MemoryBytes != 2<<30 {
		t.Fatalf("unheld card partial processes = %+v, want one [4242] using 2 GiB", got)
	}
}

func TestPartialProcessListLeavesWholeCardOwnInstanceAlone(t *testing.T) {
	ident := accelerator.CardIdent("GPU-3f", "0000:3f:00.0")
	n := occupancyNode(t, twoOwnedCards(), nil, nil)
	n.cards.heldCards = func() engine.HeldCards {
		return engine.HeldCards{Idents: []string{ident}}
	}
	prober := n.prober.(*occupiedProber)
	prober.partial = true
	prober.procs = []gpu.ComputeProcess{
		{PID: 7001, Name: "vllm", PCIeBDF: "0000:3f:00.0"},
		{PID: 4242, Name: "python3", PCIeBDF: "0000:3f:00.0"},
	}
	if got := len(readCards(n)[0].ForeignProcesses); got != 0 {
		t.Fatalf("whole-card own instance reported %d foreign processes, want 0", got)
	}
}

func TestPartialProcessListKeepsLeavingEngines(t *testing.T) {
	ident := accelerator.CardIdent("GPU-3f", "0000:3f:00.0")
	n := occupancyNode(t, twoOwnedCards(), []gpu.ComputeProcess{
		{PID: 7001, Name: "vllm", PCIeBDF: "0000:3f:00.0"},
	}, nil)
	n.cards.heldCards = func() engine.HeldCards {
		return engine.HeldCards{Idents: []string{ident}}
	}
	_ = readCards(n)

	n.cards.heldCards = func() engine.HeldCards { return engine.HeldCards{} }
	prober := n.prober.(*occupiedProber)
	prober.partial = true
	prober.procs = []gpu.ComputeProcess{
		{PID: 4242, Name: "python3", PCIeBDF: "0000:3f:00.0"},
	}
	got := readCards(n)[0].ForeignProcesses
	if len(got) != 1 || got[0].PID != 4242 {
		t.Fatalf("partial card after our instance left pids = %v, want [4242]", partialOccupancyPIDs(proto.GPUInfo{ForeignProcesses: got}))
	}
	o := &n.cards.occupancy
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.byCard[ident].engines[processID{7001, "vllm"}] {
		t.Fatalf("lost departing engine: %v", o.byCard[ident].engines)
	}
}

// The runtime can annotate a report after the process decision. Neither
// that annotation nor a missing card on a partial poll may edit the prior
// decision or consume one of the complete idle readings needed for release.
func TestPartialPollDoesNotLoseAnUnlistedCard(t *testing.T) {
	_, job := sharedCardProcesses()
	n := occupancyNode(t, twoOwnedCards(), []gpu.ComputeProcess{job}, nil)
	charge := proto.CardProcess{PID: job.PID, Name: job.Name, MemoryBytes: job.MemoryBytes}
	cards := readCards(n)
	if len(cards[0].ForeignProcesses) != 1 {
		t.Fatal("expected one initial process")
	}
	cards[0].ForeignProcesses[0].PID = 1234
	p := n.prober.(*occupiedProber)
	p.procs = nil
	checkCharge(t, n, charge)
	p.partial = true
	n.CardHealthFindings(t.Context(), twoOwnedCards()[1:], true)
	checkCharge(t, n, charge)
	p.partial = false
	for i := 1; i < occupancyReleaseRounds-1; i++ {
		checkCharge(t, n, charge)
	}
	checkCharge(t, n)
}

func TestPartialProcessIdentityAndMemory(t *testing.T) {
	known := proto.CardProcess{PID: 42, Name: "trainer", MemoryBytes: 2 << 30}
	larger := known
	larger.MemoryBytes = 5 << 30
	unknown := known
	unknown.MemoryBytes = 0
	reused := known
	reused.Name = "worker"
	for _, tc := range []struct {
		name       string
		rows, want []proto.CardProcess
	}{
		{"duplicate", []proto.CardProcess{larger, known}, []proto.CardProcess{larger}},
		{"unknown wins", []proto.CardProcess{unknown, larger}, []proto.CardProcess{unknown}},
		{"reused PID", []proto.CardProcess{reused}, []proto.CardProcess{known, reused}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := []proto.CardProcess{known}
			got := mergePartialProcesses(prior, tc.rows)
			if !slices.Equal(got, tc.want) || prior[0] != known {
				t.Fatalf("merge = %+v, want %+v, prior = %+v", got, tc.want, prior)
			}
		})
	}
}
