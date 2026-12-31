package planning

import (
	"slices"
	"strings"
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
	if !strings.HasPrefix(spec.Image, "gpuworks/gpuworks-runner:cuda13.2-vllm0.36.0-r1@sha256:") ||
		!slices.Contains(spec.ImageSources, "quay.io/"+spec.Image) ||
		!slices.Contains(spec.ImageSources, "swr.cn-southwest-2.myhuaweicloud.com/"+spec.Image) {
		t.Fatalf("expected the pinned vLLM runner and both mirrors, got %s %v", spec.Image, spec.ImageSources)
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
	if mat.Quick.GPUMemUtil != 0.90 {
		t.Fatalf("default GPU memory utilization = %v", mat.Quick.GPUMemUtil)
	}
	weights := &store.Model{Name: "Qwen4-35B-A3B-FP8", Arch: "qwen4_moe", WeightBytes: spec.WeightBytes}
	for _, tc := range []struct {
		name    string
		card    string
		mib     int64
		indexes []int
		util    float64
		fits    bool
	}{
		// A nil selection asks the scheduler to choose from two free cards.
		{"automatic", "GeForce RTX 4090", 49140, nil, 0, true},
		{"reported capacity", "GeForce RTX 4090", 49140, []int{1}, 0, true},
		{"tested lower budget", "GeForce RTX 4090", 49140, []int{1}, 0.85, true},
		{"lower utilization", "GeForce RTX 4090", 49140, []int{1}, 0.89, true},
		{"minimum capacity", "RTX 4090 48 GB", 47 << 10, []int{1}, 0, true},
		{"below capacity gate", "GeForce RTX 4090", (47 << 10) - 1, []int{1}, 0, false},
		{"standard card", "GeForce RTX 4090", 24564, []int{1}, 0, false},
		{"two cards", "GeForce RTX 4090", 49140, []int{1, 2}, 0, false},
		{"another Ada card", "L40S", 49140, []int{1}, 0, false},
		{"4090D", "GeForce RTX 4090D", 49140, []int{1}, 0, false},
		{"4090 D", "GeForce RTX 4090 D", 49140, []int{1}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := &store.Node{UUID: "ada", OS: "linux", Arch: "amd64", GPUVendor: "nvidia", RuntimeDriver: "udocker", DiskTotalKB: 2 << 30}
			available := tc.indexes
			if available == nil {
				available = []int{1, 2}
			}
			for _, idx := range available {
				node.GPUs = append(node.GPUs, store.GPU{Index: idx, Vendor: "nvidia", Name: tc.card, ComputeCapability: "8.9", MemoryTotal: tc.mib << 20})
			}
			req := LaunchRequest{
				Engine: spec.Engine, Node: node, Model: weights, Selection: selection, Quick: mat.Quick,
				Placement:  Placement{GPUIndexes: tc.indexes, TP: len(tc.indexes)},
				Topology:   DistTopology{NNodes: 1, Role: "leader"},
				ModelMount: deploy.DefaultModelMount, ServedName: "qwen4", APIPort: 31000,
				Source: LaunchSourceFromRequest(spec.Image, deploy.ContainerOverrides{}, deploy.ResourceLayer{}),
			}
			if tc.util != 0 {
				req.Quick.GPUMemUtil = tc.util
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
			chosen := plan.Output.Result.Plan.GPUIndexes
			if len(chosen) != 1 || !slices.Contains(available, chosen[0]) {
				t.Fatalf("scheduled GPUs = %v", chosen)
			}
			b := plan.Output.Breakdown
			wantBudget := int64(float64(tc.mib<<20) * req.Quick.GPUMemUtil)
			const startup = 38 << 30 // fixed per-card footprint, including runtime overhead
			if !b.Fits || b.PerGPUBytes != startup || b.KVPoolBytes != wantBudget-startup {
				t.Errorf("budget %d, got fits=%v startup=%d KV=%d", wantBudget, b.Fits, b.PerGPUBytes, b.KVPoolBytes)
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
