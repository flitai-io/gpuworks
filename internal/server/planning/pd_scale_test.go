package planning

import (
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestSelectPDScaleVictimsPriorityOrder(t *testing.T) {
	base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	units := []PDUnit{
		{NodeUUID: "n1"}, // 0: awake, inFlight=5, oldest
		{NodeUUID: "n2"}, // 1: awake, inFlight=1, older
		{NodeUUID: "n3"}, // 2: awake, inFlight=1, newer
		{NodeUUID: "n4"}, // 3: asleep
		{NodeUUID: "n5"}, // 4: starting (not running)
		{NodeUUID: "n6"}, // 5: unfilled (slot.Inst == nil)
	}
	match := UnitMatch{
		Slots: []UnitSlot{
			{Unit: Unit{Role: pdmode.RolePrefill, Index: 0}, Inst: &store.Instance{ID: 1, UUID: "awake-busy", State: proto.InstRunning, CreatedAt: base}},
			{Unit: Unit{Role: pdmode.RolePrefill, Index: 1}, Inst: &store.Instance{ID: 2, UUID: "awake-old", State: proto.InstRunning, CreatedAt: base.Add(time.Minute)}},
			{Unit: Unit{Role: pdmode.RolePrefill, Index: 2}, Inst: &store.Instance{ID: 3, UUID: "awake-new", State: proto.InstRunning, CreatedAt: base.Add(2 * time.Minute)}},
			{Unit: Unit{Role: pdmode.RolePrefill, Index: 3}, Inst: &store.Instance{ID: 4, UUID: "asleep", State: proto.InstRunning, SleepLevel: 1, CreatedAt: base}},
			{Unit: Unit{Role: pdmode.RolePrefill, Index: 4}, Inst: &store.Instance{ID: 5, UUID: "starting", State: proto.InstStarting, CreatedAt: base}},
			{Unit: Unit{Role: pdmode.RolePrefill, Index: 5}, Inst: nil},
		},
	}
	inFlight := map[string]int{"awake-busy": 5, "awake-old": 1, "awake-new": 1}

	kept, removed, drain := SelectPDScaleVictims(units, pdmode.RolePrefill, 4, nil, match, func(uuid string) int { return inFlight[uuid] })
	if len(kept) != 2 {
		t.Fatalf("kept len = %d, want 2", len(kept))
	}
	// Expected removal order: unfilled (5), starting (4), asleep (3), awake-new (2).
	wantRemovedIdx := []int{5, 4, 3, 2}
	gotRemovedIdx := make([]int, 0, len(removed))
	for _, s := range removed {
		gotRemovedIdx = append(gotRemovedIdx, s.Unit.Index)
	}
	if !slices.Equal(gotRemovedIdx, wantRemovedIdx) {
		t.Fatalf("removed indices = %v, want %v", gotRemovedIdx, wantRemovedIdx)
	}
	wantDrain := []string{"starting", "asleep", "awake-new"}
	if !slices.Equal(drain, wantDrain) {
		t.Fatalf("drain UUIDs = %v, want %v", drain, wantDrain)
	}
	// Kept must preserve original order (n1, n2).
	if kept[0].NodeUUID != "n1" || kept[1].NodeUUID != "n2" {
		t.Fatalf("kept nodes = [%s, %s], want [n1, n2]", kept[0].NodeUUID, kept[1].NodeUUID)
	}
}

func TestPDScaleGrows(t *testing.T) {
	pd := &PDPlacement{
		Mode: "vllm-nixl-ucx",
		Roles: map[string]PDRole{
			pdmode.RolePrefill: {TP: 2, Units: []PDUnit{{NodeUUID: "n1"}, {NodeUUID: "n2"}}},
			pdmode.RoleDecode:  {TP: 2, Units: []PDUnit{{NodeUUID: "n3"}}},
		},
	}
	if PDScaleGrows(pd, map[string]PDRoleScaleSpec{pdmode.RolePrefill: {From: 2, To: 1}, pdmode.RoleDecode: {From: 1, To: 2}}) {
		t.Fatal("card-neutral P<->D swap counted as growth")
	}
	if PDScaleGrows(pd, map[string]PDRoleScaleSpec{pdmode.RolePrefill: {From: 2, To: 1}}) {
		t.Fatal("scale-down counted as growth")
	}
	if !PDScaleGrows(pd, map[string]PDRoleScaleSpec{pdmode.RoleDecode: {From: 1, To: 2}}) {
		t.Fatal("scale-up not counted as growth")
	}
	// Role absent as a key in current.Roles scaling 0->1 must count as growth.
	sparse := &PDPlacement{
		Mode: "vllm-nixl-ucx",
		Roles: map[string]PDRole{
			pdmode.RoleDecode: {TP: 1, Units: []PDUnit{{NodeUUID: "n3"}}},
		},
	}
	if !PDScaleGrows(sparse, map[string]PDRoleScaleSpec{pdmode.RolePrefill: {From: 0, To: 1}}) {
		t.Fatal("scaling absent role 0->1 not counted as growth")
	}
}
