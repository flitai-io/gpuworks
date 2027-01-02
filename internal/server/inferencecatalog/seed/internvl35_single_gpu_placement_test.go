package seed

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestInternVL35DistributedPlacement(t *testing.T) {
	_, spec := catalogSpec(t, "opengvlab/internvl3_5-8b", "bf16-vllm-nvidia-general")
	for _, gpu := range []placement.GPU{
		{NNodes: 2, Count: 1, MinMemoryGiB: 16},
		{NNodes: 2, Count: 1, MinMemoryGiB: 24},
		{NNodes: 2, Count: 2, MinMemoryGiB: 16},
	} {
		got, err := placement.Resolve(t.Context(), spec.Placement.Resolver, gpu)
		if err != nil || got.Reason != "" || got.GPUMemoryMiBPerDevice != 0 || len(got.Variables) != 0 || got.Prefer != 0 {
			t.Errorf("expected sharded estimate for %+v, got %+v, err=%v", gpu, got, err)
		}
	}
}

func TestInternVL35NVIDIAAdmission(t *testing.T) {
	model, spec := catalogSpec(t, "opengvlab/internvl3_5-8b", "bf16-vllm-nvidia-general")
	if !slices.Equal(model.InputModalities, []string{"text", "image"}) {
		t.Fatalf("input modalities = %v", model.InputModalities)
	}
	index := slices.Index(spec.Args, "--limit-mm-per-prompt")
	if index < 0 || index+1 >= len(spec.Args) {
		t.Fatalf("missing multimodal limits in %v", spec.Args)
	}
	checkLimits := func(raw string) {
		t.Helper()
		var limits map[string]int
		if err := json.Unmarshal([]byte(raw), &limits); err != nil {
			t.Fatal(err)
		}
		if count, ok := limits["video"]; !ok || count != 0 || len(limits) != 1 {
			t.Fatalf("expected only video disabled, got %v", limits)
		}
	}
	checkLimits(spec.Args[index+1])
	engine, err := deploy.SelectEngine(spec.Engine)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := deploy.ResolveLaunch(builtinLaunchInput(engine, "nvidia", spec, launchOption{runtimeDriver: "docker"}, 1, 1, nil))
	if err != nil {
		t.Fatal(err)
	}
	cmd := slices.Concat(resolved.Entrypoint, resolved.Argv)
	const flag = "--limit-mm-per-prompt"
	if commandFlagCount(cmd, flag) != 1 {
		t.Fatalf("want %s exactly once in %v", flag, cmd)
	}
	checkLimits(commandFlagValue(cmd, flag))
	st, err := store.Open(filepath.Join(t.TempDir(), "internvl.db"), bus.New())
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

	// The resolver sees total capacity. Only the scheduler knows the effective share.
	for _, tc := range []struct {
		name    string
		mib     int64
		count   int
		share   float64 // zero leaves the engine default in effect
		refusal string
	}{
		{"below capacity floor", 22*1024 - 1, 1, 0.92, scheduler.ReasonPlacementRejected},
		{"22 GiB default", 22 * 1024, 1, 0, scheduler.ReasonNoFit},
		{"22 GiB raised share", 22 * 1024, 1, 0.92, ""},
		{"below default budget", 22755, 1, 0, scheduler.ReasonNoFit},
		{"first whole MiB that fits", 22756, 1, 0, ""},
		{"23034 MiB", 23034, 1, 0, ""},
		{"reduced share", 23034, 1, 0.88, scheduler.ReasonNoFit},
		{"24 GiB", 24576, 1, 0, ""},
		{"32 GiB", 32768, 1, 0, ""},
		{"tensor parallel estimate", 16384, 2, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := &store.Node{UUID: "internvl", GPUVendor: "nvidia", PathUsage: string(paths)}
			var indexes []int
			input := deploy.MaterializeInput{Engine: spec.Engine, TemplateArgs: spec.Args}
			if tc.share != 0 {
				input.Raw = map[string]any{"gpu_memory_utilization": tc.share}
			}
			for i := 0; i < tc.count; i++ {
				gpu := store.GPU{Index: i, Name: "NVIDIA test card", Vendor: "nvidia", ComputeCapability: "9.0", MemoryTotal: tc.mib << 20}
				node.GPUs = append(node.GPUs, gpu)
				indexes = append(indexes, i)
				input.Cards = append(input.Cards, deploy.CardFacts{Name: gpu.Name, MemoryTotalBytes: gpu.MemoryTotal})
			}
			launch, err := deploy.Materialize(input)
			if err != nil {
				t.Fatal(err)
			}
			checkLimits(launch.Quick.LimitMMPerPrompt)
			plan := planning.Input{
				Model: &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
				Node:  node, Engine: spec.Engine, Quick: launch.Quick, GPUIndexes: indexes,
				Consent:            scheduler.Consent{CardsChosen: true},
				RuntimeWeightBytes: spec.RuntimeWeightBytes, PlacementResolver: spec.Placement.Resolver,
			}
			if tc.count == 2 {
				t.Run("automatic fallback", func(t *testing.T) {
					auto := plan
					auto.GPUIndexes = nil
					auto.Consent.CardsChosen = false
					got := auto.Evaluate(st)
					if got.PlacementError != nil || !got.Result.OK || got.Result.Plan == nil ||
						got.Result.Plan.TP != 2 || !slices.Equal(got.Result.Plan.GPUIndexes, indexes) || got.Placement.GPUMemoryMiBPerDevice != 0 {
						t.Fatalf("expected automatic two-card placement, got %+v, err=%v", got.Result, got.PlacementError)
					}
				})
			}
			out := plan.Evaluate(st)
			if out.PlacementError != nil || out.Result.OK != (tc.refusal == "") {
				t.Fatalf("result=%+v, placement error=%v, expected refusal %q", out.Result, out.PlacementError, tc.refusal)
			}
			if tc.refusal != "" {
				if !slices.ContainsFunc(out.Result.Explain.Rejected, func(r scheduler.Rejected) bool {
					return r.TP == tc.count && r.Reason.Code == tc.refusal
				}) {
					t.Fatalf("expected %s, got %+v", tc.refusal, out.Result)
				}
				return
			}
			wantMiB := int64(20480)
			if tc.count > 1 {
				wantMiB = 0
			}
			if out.Result.Plan == nil || !slices.Equal(out.Result.Plan.GPUIndexes, indexes) || out.Placement.GPUMemoryMiBPerDevice != wantMiB {
				t.Fatalf("expected GPUs %v and placement requirement %d MiB, got %+v and %+v", indexes, wantMiB, out.Result.Plan, out.Placement)
			}
		})
	}
}
