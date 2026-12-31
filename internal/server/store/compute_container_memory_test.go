package store

import (
	"errors"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Memory is not oversold: a claim adds up what the node's other compute
// containers were given, those without cards included.
func TestAClaimKeepsToTheNodesMemory(t *testing.T) {
	f := newWSFixture(t, 2)
	sized := func(count int, memory int64) ccrow.Claim {
		claim := f.claim(count, f.nodes[0])
		claim.Want.Size.MemoryBytes = memory
		claim.Candidates[0].MemoryBytes, claim.Candidates[0].NodeMemoryBytes = memory, 100
		return claim
	}
	first := f.create(t, f.alice, "first", sized(0, 60))
	if first.Want.Size.MemoryBytes != 60 {
		t.Fatalf("the size asked for is not kept: %+v", first.Want)
	}
	try := func(count int, memory int64) error {
		_, err := f.tenant(DefaultTenantID).CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: "second", Image: "x"}, nil, sized(count, memory))
		return err
	}
	var busy *ccrow.BusyError
	for _, count := range []int{0, 1} {
		if err := try(count, 41); !errors.As(err, &busy) || !busy.Memory {
			t.Fatalf("%d cards: %v, want a refusal for memory", count, err)
		}
	}
	if err := try(1, 40); err != nil {
		t.Fatalf("what is left was refused: %v", err)
	}
	// One that waits for memory gets it once the first has stopped.
	until := time.Now().Add(time.Hour)
	waits := sized(0, 50)
	waits.Wait = &until
	third := f.create(t, f.bob, "third", waits)
	pass := map[string]ccrow.Claim{third.ID: sized(0, 50)}
	if got, err := f.s.ClaimableComputeContainersAcrossTenants(pass); err != nil || got[third.ID] {
		t.Fatalf("claimable without memory: %v %v", got, err)
	}
	if _, err := f.tenant(DefaultTenantID).StopComputeContainer(first.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.ClaimableComputeContainersAcrossTenants(pass); got[third.ID] {
		t.Fatal("a container still stopping has its memory")
	}
	if err := f.s.ApplyComputeContainerReportAcrossTenants(reportOf(first, proto.ComputeContainerStopped)); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.ClaimableComputeContainersAcrossTenants(pass); err != nil || !got[third.ID] {
		t.Fatalf("not claimable after the stop: %v %v", got, err)
	}
	if _, err := f.tenant(DefaultTenantID).ClaimWaitingComputeContainer(third.ID, pass[third.ID]); err != nil {
		t.Fatal(err)
	}
}

// A node without any card gives what waits for memory there its turn like any
// other; one that is gone does not.
func TestMemoryIsWaitedForOnANodeWithoutCards(t *testing.T) {
	f := newWSFixture(t, 0, 0)
	node, gone := f.nodes[0], f.nodes[1]
	claimOf := func(memory int64) ccrow.Claim {
		claim := f.claim(0, node)
		claim.Candidates[0].MemoryBytes, claim.Candidates[0].NodeMemoryBytes = memory, 100
		return claim
	}
	first := f.create(t, f.alice, "first", claimOf(60))
	second := f.create(t, f.bob, "second", f.waiting(claimOf(60)))
	claimable := func(claim ccrow.Claim) bool {
		t.Helper()
		got, err := f.s.ClaimableComputeContainersAcrossTenants(map[string]ccrow.Claim{second.ID: claim})
		if err != nil {
			t.Fatal(err)
		}
		return got[second.ID]
	}
	if second.State != proto.ComputeContainerWaiting || claimable(claimOf(60)) {
		t.Fatalf("without memory it is %s, claimable %v", second.State, claimable(claimOf(60)))
	}
	if _, err := f.tenant(DefaultTenantID).StopComputeContainer(first.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(first, proto.ComputeContainerStopped))
	if !claimable(claimOf(60)) {
		t.Fatal("it goes on waiting although the memory is free")
	}
	nowhere := claimOf(60)
	nowhere.Candidates[0].NodeID = gone.ID
	if err := f.s.DB().Delete(&Node{}, gone.ID).Error; err != nil {
		t.Fatal(err)
	}
	facts, _, err := f.s.readPass(map[string]ccrow.Claim{second.ID: nowhere})
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := facts.cards(nil, ccrow.Want{}, nil).exists(gone.ID); ok {
		t.Error("a node that is gone counts as there")
	}
}
