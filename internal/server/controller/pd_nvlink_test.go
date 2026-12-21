package controller

import (
	"fmt"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func nvlinkFixture(t *testing.T) *pdFixture {
	t.Helper()
	f := newPDFixture(t, "pd_exclusive_group", twoPrefillOneDecode)
	n := f.nodes["n1"]
	if err := f.st.DB().Model(n).Updates(map[string]any{"runtime_driver": "docker", "topo_json": `{"NVLinkCliques":[[0,1]]}`}).Error; err != nil {
		t.Fatal(err)
	}
	layout := fmt.Sprintf(`{"pd":{"mode":"sglang-nvidia-mooncake-nvlink","roles":{"prefill":{"tp":1,"units":[{"node_uuid":%q,"gpus":[0]}]},"decode":{"tp":1,"units":[{"node_uuid":%q,"gpus":[1]}]}}}}`, n.UUID, n.UUID)
	img := "gpuworks/gpuworks-runner:cuda13.0-sglang0.5.21-r2"
	if _, err := f.st.UpsertImage(&store.Image{ImageRef: img, Source: "custom", Engine: "sglang", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	dep, err := createTestDeployment(t, f.st, &store.Deployment{Name: "nvlink", ModelID: f.dep.ModelID, NodeID: n.ID, NodeIDs: fmt.Sprintf("[%d]", n.ID), ServedName: "qwen-mooncake-test", Engine: "sglang", Image: img, State: "active", Placement: layout, ExtraArgs: "--context-length 12288 --mem-fraction-static 0.25 --disable-cuda-graph --max-running-requests 8 --enable-metrics --dtype bfloat16"})
	if err != nil {
		t.Fatal(err)
	}
	f.dep = dep
	return f
}

func TestNVLinkReconcileNegotiatesAndReservesBothRoles(t *testing.T) {
	f := nvlinkFixture(t)
	if got := f.reconcile(t); len(got) != 0 {
		t.Fatalf("issued grants without capability: %d", len(got))
	}
	f.ctrl = New(f.st, &peersCapsHub{distributedTestHub: f.hub, caps: map[string][]string{f.nodes["n1"].UUID: {proto.CapNVLinkGroup}}}, nil)
	insts := f.reconcile(t)
	if len(insts) != 2 {
		events, _ := f.st.DeploymentEvents(f.dep.ID, 5)
		t.Fatalf("instances=%d events=%+v", len(insts), events)
	}
	for _, in := range insts {
		spec := desiredOf(t, in)
		if !in.NVLinkGrantActive || len(spec.NVLinkCards) != 2 || len(spec.GPUIndexes) != 1 || len(spec.GPUIdents) != 1 {
			t.Fatalf("%s: group %v role %v", in.Role, spec.NVLinkCards, spec.GPUIndexes)
		}
		if (in.Role == "prefill") != (spec.GPUIndexes[0] == 0) {
			t.Fatalf("%s got %v", in.Role, spec.GPUIndexes)
		}
	}
	failed := insts[0]
	failed.State = proto.InstFailed
	if done, err := f.ctrl.finalizeInstanceRemoval(t.Context(), failed, true); err != nil || done {
		t.Fatalf("unconfirmed removal: done=%t err=%v", done, err)
	}
	if row, err := f.st.InstanceByUUID(failed.UUID); err != nil || !row.NVLinkGrantActive {
		t.Fatalf("lost pending group: %v", err)
	}
	if len(f.reconcile(t)) != 2 {
		t.Fatal("reconcile created excess workers")
	}
}

func TestStoppedNVLinkRankWaitsForCleanupBeforeReplacement(t *testing.T) {
	f := nvlinkFixture(t)
	f.ctrl = New(f.st, &peersCapsHub{distributedTestHub: f.hub, caps: map[string][]string{f.nodes["n1"].UUID: {proto.CapNVLinkGroup}}}, nil)
	insts := f.reconcile(t)
	if len(insts) != 2 || !insts[0].NVLinkGrantActive {
		t.Fatalf("expected both ranks to hold an NVLink grant, got %d ranks", len(insts))
	}
	insts[0].State = proto.InstStopped
	waiting, err := f.ctrl.settleRetiring(t.Context(), f.dep, insts)
	if err != nil || !waiting {
		t.Fatalf("replacement must wait for agent cleanup: waiting=%t err=%v", waiting, err)
	}
}

func TestNVLinkReconcileWaitsForRetiringGrantBeforeLaunching(t *testing.T) {
	f := nvlinkFixture(t)
	mode, ok := pdmode.Lookup("sglang-nvidia-mooncake-nvlink")
	if !ok {
		t.Fatal("missing NVLink mode")
	}
	for _, state := range []string{proto.InstFailed, proto.InstDraining, proto.InstRemoving, proto.InstPendingRemoval} {
		d := &unitDeployment{
			dep: f.dep, pd: &pdDeployment{mode: mode},
			insts: []store.Instance{{State: state, NVLinkGrantActive: true}},
		}
		launched, err := f.ctrl.launchPDGeneration(t.Context(), d, nil, planning.UnitSlot{}, nil, 1)
		if err != nil || launched {
			t.Fatalf("must wait without reporting a busy grant while %s: launched=%v err=%v", state, launched, err)
		}
	}
}

func TestNVLinkEmptyDecodeDoesNotBlockFailedPrefillCleanup(t *testing.T) {
	f := nvlinkFixture(t)
	node := f.nodes["n1"].UUID
	f.ctrl = New(f.st, &peersCapsHub{distributedTestHub: f.hub, caps: map[string][]string{node: {proto.CapNVLinkGroup}}}, nil)
	insts := f.reconcile(t)
	if len(insts) != 2 {
		t.Fatalf("expected two ranks, got %d", len(insts))
	}
	var failed string
	for _, inst := range insts {
		if inst.Role == "decode" {
			if err := f.st.DB().Delete(&inst).Error; err != nil {
				t.Fatal(err)
			}
			continue
		}
		failed = inst.UUID
		if err := f.st.DB().Model(&inst).Update("state", proto.InstFailed).Error; err != nil {
			t.Fatal(err)
		}
	}
	got := f.reconcile(t)
	if !removedByHub(f.hub, node, failed) {
		t.Fatal("empty decode slot prevented removal of failed prefill")
	}
	if len(got) != 1 || got[0].UUID != failed || !got[0].NVLinkGrantActive {
		t.Fatal("replacement must wait for confirmation before reusing the grant")
	}
}
