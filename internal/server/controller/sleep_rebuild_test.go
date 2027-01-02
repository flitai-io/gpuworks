package controller

import (
	"fmt"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestPlannedWakeRebuildKeepsTheRetryBudget(t *testing.T) {
	for _, replicas := range []int{1, 3} {
		t.Run(fmt.Sprintf("replicas_%d", replicas), func(t *testing.T) {
			st, hub, nodes, model := poolFixture(t, "sleep_rebuild", 1, replicas)
			dep := poolDeployment(t, st, model, nodes[0].ID, replicas, store.PlacementBinpack, nil)
			c := New(st, hub, nil)
			c.Retries().Set(0, 3)
			reconcile := func() {
				t.Helper()
				if err := c.reconcileDeployment(t.Context(), dep.ID); err != nil {
					t.Fatal(err)
				}
			}
			order := func(level int) {
				t.Helper()
				if err := st.OrderDeploymentSleep(dep.ID, level, proto.SleepModeWait); err != nil {
					t.Fatal(err)
				}
			}
			report := func(status proto.InstanceStatus) {
				t.Helper()
				if err := st.UpdateInstanceStatus(status); err != nil {
					t.Fatal(err)
				}
			}
			reconcile()
			for cycle, level := range []int{1, 2, 1, 2} {
				before := instancesOf(t, st, dep.ID)
				if len(before) != replicas {
					t.Fatalf("cycle %d: got %d instances, want %d", cycle, len(before), replicas)
				}
				for _, inst := range before {
					report(proto.InstanceStatus{UUID: inst.UUID, State: proto.InstRunning})
				}
				order(level)
				retiring := make(map[string]bool)
				for _, inst := range instancesOf(t, st, dep.ID) {
					retiring[inst.UUID] = true
					report(proto.InstanceStatus{UUID: inst.UUID, State: proto.InstRunning, SleepLevel: level, SleepGen: inst.DesiredSleepGen})
				}
				order(0)
				for uuid := range retiring {
					report(proto.InstanceStatus{UUID: uuid, State: proto.InstRemoving})
				}
				reconcile()
				pending := instancesOf(t, st, dep.ID)
				if len(pending) != replicas {
					t.Fatalf("cycle %d: replaced a sleeper before stop confirmation", cycle)
				}
				for _, inst := range pending {
					if !retiring[inst.UUID] || inst.State != proto.InstRemoving {
						t.Fatalf("cycle %d: expected original sleeper to be retiring, got %s %s", cycle, inst.UUID, inst.State)
					}
					report(proto.InstanceStatus{UUID: inst.UUID, State: proto.InstStopped})
				}
				reconcile()
				after := instancesOf(t, st, dep.ID)
				if len(after) != replicas {
					t.Fatalf("cycle %d: retired rows or exhausted retries, got %d rows, want %d", cycle, len(after), replicas)
				}
				for _, inst := range after {
					spec, err := inst.DesiredState()
					if err != nil {
						t.Fatal(err)
					}
					if retiring[inst.UUID] || !proto.InstanceFillsReplica(inst.State) || spec.DesiredSleep != 0 {
						t.Fatalf("cycle %d: expected an awake replacement, got %s %s", cycle, inst.UUID, inst.State)
					}
				}
			}
		})
	}
}
