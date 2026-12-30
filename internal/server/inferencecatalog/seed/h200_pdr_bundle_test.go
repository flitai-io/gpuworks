package seed

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestH200PrefillDecodePlacement(t *testing.T) {
	for _, name := range []string{"fp4-callable-h200-1p1d", "fp4-callable-h200-1p1d-optimized"} {
		t.Run(name, func(t *testing.T) {
			testH200PrefillDecodePlacement(t, name)
		})
	}
}

func testH200PrefillDecodePlacement(t *testing.T, name string) {
	t.Helper()
	model, spec := catalogSpec(t, "deepseek-ai/deepseek-v4.1-flash-1214", name)
	if spec.Engine != "callable" || spec.PDMode != "" {
		t.Fatalf("want one callable instance with internal routing, got %s/%s", spec.Engine, spec.PDMode)
	}
	if wantExplicit := name == "fp4-callable-h200-1p1d"; spec.Placement.RequiresSpecName() != wantExplicit {
		t.Fatalf("only the PD A baseline should require explicit selection: %s", name)
	}
	predicate := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, CC: spec.GPUs.CC, Name: spec.GPUs.Name}
	for name, want := range map[string]bool{"NVIDIA H200": true, "NVIDIA H20-3e": false, "NVIDIA H100": false} {
		card := chipmatch.ReportedGPU(name, "nvidia", "sm_90", "9.0")
		if chipmatch.Evaluate(card, predicate).Matched != want {
			t.Errorf("unexpected GPU match for %s, want %t", name, want)
		}
	}
	for _, tc := range []struct {
		count, nodes int
		gib          float64
		admit        bool
	}{
		{8, 1, 140, true},
		{8, 1, 139, false},
		{4, 1, 140, false},
		{8, 2, 140, false},
	} {
		result, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
			Count: tc.count, NNodes: tc.nodes, Vendor: "nvidia", MinMemoryGiB: tc.gib,
		})
		if err != nil || (result.Reason == "") != tc.admit || (tc.admit && result.GPUMemoryMiBPerDevice != 141312) {
			t.Errorf("placement %+v: got %+v, err=%v", tc, result, err)
		}
	}
	// The 138 GiB reservation exceeds the engine's usual 90% limit.
	// Only the full-card placement contract can admit the real eight-card host.
	st, err := store.Open(filepath.Join(t.TempDir(), "h200.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	meta, err := json.Marshal(model.ModelConfig)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 2 << 40}})
	if err != nil {
		t.Fatal(err)
	}
	node := &store.Node{UUID: "h200", GPUVendor: "nvidia", PathUsage: string(paths)}
	var cards []deploy.CardFacts
	var indexes []int
	for i := range 8 {
		const memory = 143771 << 20
		node.GPUs = append(node.GPUs, store.GPU{Index: i, Name: "NVIDIA H200", Vendor: "nvidia",
			ComputeCapability: "9.0", MemoryTotal: memory})
		cards = append(cards, deploy.CardFacts{Name: "NVIDIA H200", MemoryTotalBytes: memory})
		indexes = append(indexes, i)
	}
	launch, err := deploy.Materialize(deploy.MaterializeInput{Engine: spec.Engine, TemplateArgs: spec.Args, Cards: cards})
	if err != nil {
		t.Fatal(err)
	}
	out := (planning.Input{
		Model: &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
		Node:  node, Engine: spec.Engine, Quick: launch.Quick, GPUIndexes: indexes,
		PlacementResolver: spec.Placement.Resolver,
	}).Evaluate(st)
	if !out.Result.OK || out.Result.Plan == nil || len(out.Result.Plan.GPUIndexes) != 8 || out.Placement.GPUMemoryMiBPerDevice != 141312 {
		t.Fatalf("the full-card contract must admit 141312 MiB on each H200: %+v, error=%v", out.Result, out.PlacementError)
	}
}

func TestH200PDStartupBudgets(t *testing.T) {
	for _, name := range []string{"fp4-callable-h200-1p1d", "fp4-callable-h200-1p1d-optimized"} {
		_, spec := catalogSpec(t, "deepseek-ai/deepseek-v4.1-flash-1214", name)
		// Each role starts eight Uvicorn workers. Under PRoot the default
		// heartbeat can expire before the last tokenizer has even imported.
		timeout, err := strconv.Atoi(spec.Env["SGLANG_UVICORN_WORKER_HEALTHCHECK_TIMEOUT"])
		if err != nil || timeout < 180 {
			t.Errorf("%s: tokenizer health check must allow cold startup, got %ds", name, timeout)
		}
		const flag = "--startup-timeout"
		if spec.StartTimeoutSec < 7200 || commandFlagCount(spec.Args, flag) != 1 || commandFlagValue(spec.Args, flag) != strconv.Itoa(spec.StartTimeoutSec) {
			t.Errorf("%s: supervisor and agent must share the cold-start budget, got %v / %ds", name, spec.Args, spec.StartTimeoutSec)
		}
	}
}
