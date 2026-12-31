package planning

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestQwen4RTX4090SingleCardFP8(t *testing.T) {
	model, spec := loadQwen4SeedSpec(t, "fp8-vllm-nvidia-rtx4090-48g")
	// The 24 and 48 GB editions report the same name and compute capability.
	if !spec.Placement.RequiresSpecName() {
		t.Fatal("the 48 GB profile must not take over implicit selection on a 24 GB card")
	}
	if spec.Weights.Quantization != "fp8" || spec.Engine != "vllm" {
		t.Fatalf("unexpected recipe: %s %s", spec.Weights.Quantization, spec.Engine)
	}
	// Each rank sees only its own cards, even when the request spans two nodes.
	split, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
		Vendor: "nvidia", Count: 1, NNodes: 2, MinMemoryGiB: 49140.0 / 1024,
	})
	if err != nil || split.Reason == "" {
		t.Fatalf("expected refusal for two nodes with one card each, got %+v, err=%v", split, err)
	}
	st, err := store.Open(memdb.DSN(t, "qwen4_4090"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	selection := catalogSelectionFromSeedSpec(t, model, spec)
	mat, err := deploy.Materialize(deploy.MaterializeInput{Engine: spec.Engine, TemplateArgs: spec.Args})
	if err != nil {
		t.Fatal(err)
	}
	weights := &store.Model{Name: "Qwen4-35B-A3B-FP8", Arch: "qwen4_moe", WeightBytes: spec.WeightBytes}
	for _, tc := range []struct {
		name    string
		card    string
		mib     int64
		indexes []int
		fits    bool
	}{
		// Inventory on the test node reports 49,140 MiB, just under 48 GiB.
		{"reported capacity", "GeForce RTX 4090", 49140, []int{1}, true},
		{"standard card", "GeForce RTX 4090", 24564, []int{1}, false},
		{"two cards", "GeForce RTX 4090", 49140, []int{1, 2}, false},
		{"another Ada card", "L40S", 49140, []int{1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := &store.Node{UUID: "ada", OS: "linux", Arch: "amd64", GPUVendor: "nvidia", RuntimeDriver: "udocker", DiskTotalKB: 2 << 30}
			for _, idx := range tc.indexes {
				node.GPUs = append(node.GPUs, store.GPU{Index: idx, Vendor: "nvidia", Name: tc.card, ComputeCapability: "8.9", MemoryTotal: tc.mib << 20})
			}
			req := LaunchRequest{
				Engine: spec.Engine, Node: node, Model: weights, Selection: selection, Quick: mat.Quick,
				Placement:  Placement{GPUIndexes: tc.indexes, TP: len(tc.indexes)},
				Topology:   DistTopology{NNodes: 1, Role: "leader"},
				ModelMount: deploy.DefaultModelMount, ServedName: "qwen4", APIPort: 31000,
				Source: LaunchSourceFromRequest(spec.Image, deploy.ContainerOverrides{}, deploy.ResourceLayer{}),
			}
			plan, refusal, err := PlanTemplateLaunch(t.Context(), st, storeNetworks(st), node, req, selection)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.fits {
				if refusal == nil || refusal.Code != scheduler.ReasonPlacementRejected {
					t.Fatalf("want placement refusal, got %+v", refusal)
				}
				return
			}
			if refusal != nil || plan.Output.Result.Plan == nil {
				t.Fatalf("expected a valid single-card plan, got %+v", refusal)
			}
			if !slices.Equal(plan.Output.Result.Plan.GPUIndexes, tc.indexes) {
				t.Fatalf("scheduled GPUs = %v", plan.Output.Result.Plan.GPUIndexes)
			}
			args := plan.Resolved.Argv
			for flag, want := range map[string]string{
				"--max-model-len": "262144", "--max-num-seqs": "16", "--kv-cache-dtype": "fp8",
				"--tool-call-parser": "qwen4", "--reasoning-parser": "qwen4",
				"--limit-mm-per-prompt": `{"image":0,"video":0}`,
			} {
				i := slices.Index(args, flag)
				if i < 0 || i+1 >= len(args) || args[i+1] != want {
					t.Errorf("want %s %s in %v", flag, want, args)
				}
			}
		})
	}
}
