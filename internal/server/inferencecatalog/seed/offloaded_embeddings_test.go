package seed

import (
	"encoding/json"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestOffloadedEmbeddingAdmission(t *testing.T) {
	// Byte ranges in the pinned safetensors headers. Projections and the
	// normal token embeddings remain on the device.
	const (
		tables       = 98_305_579_008 + 98_308_270_592
		nvidiaScales = 3_072_049_344 + 3_072_133_456
		ple          = 128 * 2_500_012 * 160 * 2
	)
	st, err := store.Open(":memory:", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, tc := range []struct {
		model, spec, gpu string
		cards, gib       int
		disk, host       int64
	}{
		{"qwen/qwen3.8-flash-next", "int8-vllm-910b-tp4", "910B3", 4, 64, 245_413_330_966, ple},
		{"qwen/qwen3.8-flash-next", "int8-vllm-910b-tp4-mtp", "910B3", 4, 64, 245_413_330_966, ple},
		{"deepseek-ai/deepseek-v4.1-flash-1017", "fp4-vllm-nvidia-b200-tp2", "NVIDIA B200", 2, 180, 510_296_708_312, tables + nvidiaScales},
	} {
		t.Run(tc.spec, func(t *testing.T) {
			m, s := catalogSpec(t, tc.model, tc.spec)
			var cfg struct {
				CPUOffload bool `json:"cpu_offload"`
			}
			if err := json.Unmarshal([]byte(commandFlagValue(s.Args, "--engram-config")), &cfg); err != nil || !cfg.CPUOffload {
				t.Fatalf("expected CPU offload, err=%v", err)
			}
			meta, err := json.Marshal(m.ModelConfig)
			if err != nil {
				t.Fatal(err)
			}
			node := &store.Node{GPUVendor: s.GPUs.Vendor, RuntimeDriver: "docker", Arch: "arm64", GPUCount: tc.cards}
			if s.GPUs.Vendor == "nvidia" {
				node.Arch = "amd64"
			}
			indexes := make([]int, tc.cards)
			for i := range indexes {
				indexes[i] = i
				node.GPUs = append(node.GPUs, store.GPU{Index: i, Vendor: s.GPUs.Vendor, Name: tc.gpu, MemoryTotal: int64(tc.gib) << 30})
			}
			mat, err := deploy.Materialize(deploy.MaterializeInput{Engine: s.Engine, TemplateArgs: s.Args})
			if err != nil {
				t.Fatal(err)
			}
			dp, err := deploy.PlacementDataParallel(s.Engine, mat.Quick.DP, s.Args, nil)
			if err != nil {
				t.Fatal(err)
			}
			in := planning.Input{
				Node: node, Engine: s.Engine, GPUIndexes: indexes,
				Model: &store.Model{Name: m.ModelID, Meta: string(meta), WeightBytes: s.WeightBytes},
				Quick: mat.Quick, Parallel: parallelism.Spec{DP: dp},
				ExpertParallel:     deploy.ExpertParallelAcrossReplicas(s.Engine, s.Args, nil),
				RuntimeWeightBytes: s.RuntimeWeightBytes, PlacementResolver: s.Placement.Resolver,
			}
			out := in.Evaluate(st)
			if !out.Result.OK || out.PlacementError != nil || out.Result.Plan == nil || len(out.Result.Plan.GPUIndexes) != tc.cards {
				t.Fatalf("expected %d cards, result=%+v placement=%v", tc.cards, out.Result, out.PlacementError)
			}
			if s.WeightBytes != tc.disk || s.RuntimeWeightBytes != tc.disk-tc.host {
				t.Fatalf("disk/resident = %d/%d, want %d/%d", s.WeightBytes, s.RuntimeWeightBytes, tc.disk, tc.disk-tc.host)
			}
		})
	}
}
