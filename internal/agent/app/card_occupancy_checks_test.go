package app

import (
	"context"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/proto"
)

// The first card has no observed processes, the second has a known job.
// A failed observation can neither establish a pass nor erase the warning.
func TestCardOccupancyCheckRequiresObservation(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		probeFailed, unknown bool
		err                  error
		code                 string
	}{
		{name: "complete"},
		{name: "probe failed", probeFailed: true, code: proto.CardCheckSkipProbeFailed},
		{name: "process query failed", err: context.DeadlineExceeded, code: proto.CardCheckSkipUnavailable},
		{name: "desired instances unknown", unknown: true, code: proto.CardCheckSkipDeferred},
		{name: "partial", err: gpu.ErrPartialProcessList, code: proto.CardCheckSkipUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := gpu.ComputeProcess{PID: 4242, Name: "trainer", PCIeBDF: twoOwnedCards()[1].PCIeBDF}
			n := occupancyNode(t, twoOwnedCards(), []gpu.ComputeProcess{job}, nil)
			if got := readCards(n)[1].ForeignProcesses; len(got) != 1 {
				t.Fatalf("initial job = %+v", got)
			}
			if tc.unknown {
				n.cards.heldCards = nil
			}
			n.prober.(*occupiedProber).err = tc.err
			cards := twoOwnedCards()
			n.CardHealthFindings(t.Context(), cards, !tc.probeFailed)
			status := proto.CheckPass
			if tc.code != "" {
				status = proto.CheckSkip
			}
			if got := checksOf(cards[0])[accelerator.CheckOccupancy]; got.Status != status || got.Code != tc.code {
				t.Fatalf("idle card = %+v, want %s %s", got, status, tc.code)
			}
			if got := checksOf(cards[1])[accelerator.CheckOccupancy]; got.Status != proto.CheckWarn || got.Code != proto.CardCheckForeignProcesses {
				t.Fatalf("busy card lost warning: %+v", got)
			}
		})
	}
}
