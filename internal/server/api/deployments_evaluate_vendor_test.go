package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/planning"
)

// The evaluate form refuses a manual multi-node replica whose ranks span
// GPU vendors, on the node list (GWKS-590, ADR 0057 2026-12-02 revision).
func TestEvaluateRefusesAMultiNodeReplicaAcrossVendors(t *testing.T) {
	evaluate, modelID, st := newParallelEvaluateWith(t, nil)
	status := nodeStatusTwoGPUs("par-b", 1)
	status.Sys.GPUVendor, status.Sys.Framework, status.Sys.FrameworkVersion = "ascend", "cann", "8.0"
	for i := range status.GPUs {
		status.GPUs[i] = proto.GPUInfo{Index: i, Name: "Ascend910B4", Vendor: "ascend", ArchID: "910B4", MemoryTotalBytes: 64 << 30, Healthy: true}
	}
	if err := st.UpdateNodeStatus("par-b", status); err != nil {
		t.Fatal(err)
	}
	out := evaluate(fmt.Sprintf(`{"model_id":%d,"engine":"vllm","nnodes":2,"node_uuids":["par-a","par-b"],"placement":{"tp":2}}`, modelID))
	if out.OK || len(out.Errors) != 1 || out.Errors[0].Field != "node_uuids" || out.Errors[0].Code != messages.ErrorDistributedVendorMismatch {
		t.Fatalf("cross-vendor evaluate = ok %v errors %+v", out.OK, out.Errors)
	}
	if p := out.Errors[0].Params; p["rank"] != float64(1) || p["node"] != "par-b" || p["vendor"] != "ascend" || p["expected_vendor"] != "nvidia" {
		t.Fatalf("params = %v", p)
	}
	// With TP and PP left blank the platform recommends them; the node list
	// is refused the same way before any rank is tried.
	out = evaluate(fmt.Sprintf(`{"model_id":%d,"engine":"vllm","nnodes":2,"node_uuids":["par-a","par-b"]}`, modelID))
	if out.OK || len(out.Errors) != 1 || out.Errors[0].Field != "node_uuids" || out.Errors[0].Code != messages.ErrorDistributedVendorMismatch {
		t.Fatalf("cross-vendor evaluate with a recommended layout = ok %v errors %+v", out.OK, out.Errors)
	}
}

// Mixed architectures of one vendor stay deployable: the evaluation is ok
// and carries the DISTRIBUTED_ARCH_MIXED warning naming the rank. This is
// the H20 with RTX 3090 pair of GWKS-590.
func TestEvaluateWarnsAboutAMultiNodeReplicaAcrossArchitectures(t *testing.T) {
	evaluate, modelID, st := newParallelEvaluateWith(t, nil)
	status := nodeStatusTwoGPUs("par-b", 1)
	for i := range status.GPUs {
		status.GPUs[i] = proto.GPUInfo{Index: i, Name: "NVIDIA GeForce RTX 3090", Vendor: "nvidia", ArchID: "sm_86", ComputeCapability: "8.6", MemoryTotalBytes: 80 << 30, Healthy: true}
	}
	if err := st.UpdateNodeStatus("par-b", status); err != nil {
		t.Fatal(err)
	}
	h := &apiHandlers{d: Deps{Store: st}}
	nodes, err := h.deployments().PrepareDistributedDeployRequest(&dto.DeployRequest{Engine: "vllm", NNodes: 2, NodeUUIDs: []string{"par-a", "par-b"}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !planning.ReplicaCrossesSM90(nodes) {
		t.Fatal("recommendation must see H20 and 3090 cards before rank trials")
	}
	auto := evaluate(fmt.Sprintf(`{"model_id":%d,"engine":"vllm","image":"gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1","nnodes":2,"node_uuids":["par-a","par-b"]}`, modelID))
	if !auto.OK || len(auto.RankCommands) != 2 {
		t.Fatalf("automatic mixed layout: errors=%+v ranks=%d", auto.Errors, len(auto.RankCommands))
	}
	for _, cmd := range auto.RankCommands {
		if !slices.Contains(cmd.Argv, "--disable-flashinfer-autotune") {
			t.Errorf("automatic rank lacks shared warmup: %v", cmd.Argv)
		}
	}
	out := evaluate(fmt.Sprintf(`{"model_id":%d,"engine":"vllm","image":"gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1","nnodes":2,"node_uuids":["par-a","par-b"],"placement":{"tp":2}}`, modelID))
	if !out.OK || len(out.Errors) != 0 {
		t.Fatalf("mixed-architecture evaluate = ok %v errors %+v", out.OK, out.Errors)
	}
	var warnings []messages.Warning
	if err := json.Unmarshal(out.Warnings, &warnings); err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, w := range warnings {
		if w.Code != messages.WarningDistributedArchMixed {
			continue
		}
		found++
		if w.Params["rank"] != float64(1) || w.Params["node"] != "par-b" || w.Params["arch"] != "ampere" || w.Params["expected_arch"] != "hopper" {
			t.Fatalf("warning params = %v", w.Params)
		}
	}
	if found != 1 {
		t.Fatalf("warnings = %s, want one %s", out.Warnings, messages.WarningDistributedArchMixed)
	}
	// One architecture: no warning.
	if len(out.RankCommands) != 2 {
		t.Fatalf("got %d commands, want both TP ranks", len(out.RankCommands))
	}
	for _, cmd := range out.RankCommands {
		if !slices.Contains(cmd.Argv, "--disable-flashinfer-autotune") || !slices.Contains(cmd.Argv, "--compilation-config.pass_config.fuse_allreduce_rms") || cmd.Env["VLLM_ALLREDUCE_USE_FLASHINFER"] != "0" {
			t.Errorf("rank %d: asymmetric FlashInfer collective still enabled: %v", cmd.NodeRank, cmd.Argv)
		}
		if got := cmd.Env["VLLM_ALLREDUCE_USE_SYMM_MEM"]; got != "0" {
			t.Errorf("rank %d: VLLM_ALLREDUCE_USE_SYMM_MEM = %q, want 0", cmd.NodeRank, got)
		}
	}

	pp := evaluate(fmt.Sprintf(`{"model_id":%d,"engine":"vllm","image":"gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1","nnodes":2,"node_uuids":["par-b","par-a"],"placement":{"tp":1,"pp":2}}`, modelID))
	if !pp.OK || len(pp.RankCommands) != 2 {
		t.Fatalf("PP preview: %+v", pp.Errors)
	}
	for _, cmd := range pp.RankCommands {
		if !slices.Contains(cmd.Argv, "--disable-flashinfer-autotune") || slices.Contains(cmd.Argv, "--compilation-config.pass_config.fuse_allreduce_rms") || cmd.Env["VLLM_ALLREDUCE_USE_SYMM_MEM"] != "" {
			t.Errorf("rank %d: PP needs matching warmup but no TP overrides: %v", cmd.NodeRank, cmd.Argv)
		}
	}

	same := nodeStatusTwoGPUs("par-b", 1)
	if err := st.UpdateNodeStatus("par-b", same); err != nil {
		t.Fatal(err)
	}
	out = evaluate(fmt.Sprintf(`{"model_id":%d,"engine":"vllm","image":"gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1","nnodes":2,"node_uuids":["par-a","par-b"],"placement":{"tp":2}}`, modelID))
	if !out.OK || len(out.RankCommands) != 2 {
		t.Fatalf("same architecture: ok %v, got %d commands", out.OK, len(out.RankCommands))
	}
	for _, cmd := range out.RankCommands {
		if _, ok := cmd.Env["VLLM_ALLREDUCE_USE_SYMM_MEM"]; ok || slices.Contains(cmd.Argv, "--disable-flashinfer-autotune") {
			t.Errorf("rank %d: same-architecture TP must keep the engine default", cmd.NodeRank)
		}
	}
	if string(out.Warnings) != "" && json.Unmarshal(out.Warnings, &warnings) == nil {
		for _, w := range warnings {
			if w.Code == messages.WarningDistributedArchMixed {
				t.Fatalf("one architecture warned: %s", out.Warnings)
			}
		}
	}
}
