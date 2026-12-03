package planning

import (
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A card a job run holds is charged as a whole card: placement never offers
// it, the ranking counts it held, the fleet and node views show it awake with
// the run, and it is placeable again the moment the run lets it go.
func TestAJobRunsCardsAreNotOfferedToPlacement(t *testing.T) {
	c := newYieldCards(t, 2)
	req := scheduler.Request{WeightBytes: 4 << 30, HeadCount: 8, GPUMemUtil: 0.6, AllowedTPs: []int{1}}
	hold := func(run string, index int, held bool) {
		t.Helper()
		var n int64
		c.st.DB().Model(&store.AppJobRunCard{}).Where("run_id = ? AND gpu_index = ?", run, index).Count(&n)
		if n > 0 {
			if err := c.st.DB().Model(&store.AppJobRunCard{}).Where("run_id = ? AND gpu_index = ?", run, index).Update("held", held).Error; err != nil {
				t.Fatal(err)
			}
			return
		}
		row := store.AppJobRunCard{RunID: run, GPUIndex: index, NodeID: c.node.ID, Held: held}
		if err := c.st.DB().Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	hold("jobrun-000000000001", 0, true)

	alloc := GPUAllocations(c.st, c.node)
	if a := alloc[0]; !a.WholeGPUAllocated || a.AllocatedBytes != 16<<30 || a.JobRun != "jobrun-000000000001" || len(a.Instances) != 0 {
		t.Fatalf("card 0 = %+v, want wholly held by the run", a)
	}
	if a := alloc[1]; a.WholeGPUAllocated || a.AllocatedBytes != 0 || a.JobRun != "" {
		t.Fatalf("card 1 = %+v, want free", a)
	}
	res := scheduler.Schedule(req, NodeSnapshot(c.st, c.node, true, ""))
	if !res.OK || !reflect.DeepEqual(res.Plan.GPUIndexes, []int{1}) {
		t.Fatalf("placement = %+v, want card 1 only", res)
	}
	held, err := HeldGPUs(c.st, "")
	if err != nil || !held[c.node.ID][0] || held[c.node.ID][1] {
		t.Fatalf("held = %v %v", held, err)
	}
	cards, err := NodeCards(c.st, c.node)
	if err != nil || cards[0].JobRun != "jobrun-000000000001" || cards[0].State(true) != CardJobRun || cards[1].State(true) != CardFree {
		t.Fatalf("node cards = %+v %v", cards, err)
	}
	fleet, err := FleetCards(c.st, []store.Node{*c.node})
	if err != nil || !reflect.DeepEqual(fleet.Cards[c.node.ID], cards) {
		t.Fatalf("fleet cards = %+v %v, want the node's own %+v", fleet, err, cards)
	}
	allocs, err := FleetAllocations(c.st, []store.Node{*c.node}, nil, nil)
	if err != nil || !reflect.DeepEqual(allocs[c.node.ID][0], alloc[0]) {
		t.Fatalf("fleet allocations = %+v %v", allocs, err)
	}

	hold("jobrun-000000000002", 1, true)
	if res := scheduler.Schedule(req, NodeSnapshot(c.st, c.node, true, "")); res.OK {
		t.Fatalf("placed on cards two runs hold: %+v", res.Plan)
	}
	// The run ends: its card is placeable at once.
	hold("jobrun-000000000001", 0, false)
	res = scheduler.Schedule(req, NodeSnapshot(c.st, c.node, true, ""))
	if !res.OK || !reflect.DeepEqual(res.Plan.GPUIndexes, []int{0}) {
		t.Fatalf("placement after the run ended = %+v", res)
	}
}

// A card a workspace holds (a row of the same claim table, holder
// workspace) is charged as a whole card like a job run's, named as the
// workspace's: placement never offers it, the ranking counts it held, the
// node and fleet views show it in state workspace.
func TestAWorkspacesCardsAreNotOfferedToPlacement(t *testing.T) {
	c := newYieldCards(t, 2)
	req := scheduler.Request{WeightBytes: 4 << 30, HeadCount: 8, GPUMemUtil: 0.6, AllowedTPs: []int{1}}
	row := store.AppJobRunCard{RunID: "ws-000000000001", GPUIndex: 0, NodeID: c.node.ID, Held: true, Holder: store.CardHolderWorkspace}
	if err := c.st.DB().Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	alloc := GPUAllocations(c.st, c.node)
	if a := alloc[0]; !a.WholeGPUAllocated || a.AllocatedBytes != 16<<30 || a.Workspace != "ws-000000000001" || a.JobRun != "" {
		t.Fatalf("card 0 = %+v, want wholly held by the workspace", a)
	}
	res := scheduler.Schedule(req, NodeSnapshot(c.st, c.node, true, ""))
	if !res.OK || !reflect.DeepEqual(res.Plan.GPUIndexes, []int{1}) {
		t.Fatalf("placement = %+v, want card 1 only", res)
	}
	held, err := HeldGPUs(c.st, "")
	if err != nil || !held[c.node.ID][0] || held[c.node.ID][1] {
		t.Fatalf("held = %v %v", held, err)
	}
	cards, err := NodeCards(c.st, c.node)
	if err != nil || cards[0].Workspace != "ws-000000000001" || cards[0].JobRun != "" || cards[0].State(true) != CardWorkspace ||
		cards[1].State(true) != CardFree {
		t.Fatalf("node cards = %+v %v", cards, err)
	}
	fleet, err := FleetCards(c.st, []store.Node{*c.node})
	if err != nil || !reflect.DeepEqual(fleet.Cards[c.node.ID], cards) {
		t.Fatalf("fleet cards = %+v %v, want the node's own %+v", fleet, err, cards)
	}
}

// The ledger and a job run's claim ask one rule of an instance: whether it
// holds a claim on its cards.
func TestTheLedgerAndAJobRunShareTheClaimRule(t *testing.T) {
	for _, state := range []string{proto.InstPending, proto.InstStarting, proto.InstRunning, proto.InstStopped, proto.InstFailed, proto.InstDraining} {
		for _, phase := range []string{"", proto.PhaseSleep} {
			in := store.Instance{State: state, Phase: phase}
			want := state != proto.InstStopped && (state != proto.InstFailed || phase == proto.PhaseSleep)
			if holdsClaim(&in) != want || proto.InstanceClaimsCards(state, phase) != want {
				t.Fatalf("%s/%s: ledger %v, store %v, want %v", state, phase, holdsClaim(&in), proto.InstanceClaimsCards(state, phase), want)
			}
		}
	}
}
