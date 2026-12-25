package seed

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The physical floor and the smallest whole MiB that passes the default
// engine budget are separate. Do not turn the latter into a hard chip filter.
func TestDefaultProfileMemoryBoundaries(t *testing.T) {
	st, err := store.Open(":memory:", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, tc := range []struct {
		model, spec, device         string
		cards, floorGiB, defaultMiB int
	}{
		{"deepseek-ai/deepseek-v4.1-flash-1214", "w4a8-sglang-hygon-bw-dp8-dspark", "BW1000", 8, 63, 64736},
		{"deepseek-ai/deepseek-v4.1-flash-1214", "w4a8-sglang-hygon-k100ai-tp8-dspark", "K100_AI", 8, 63, 64736},
		{"lgai-exaone/exaone-3.5-7.8b-instruct", "bf16-sglang-ascend-a46ce418", "910B3", 1, 32, 34903},
		{"lgai-exaone/exaone-3.5-7.8b-instruct", "bf16-sglang-ascend-a3-a46ce418", "910C", 1, 32, 34903},
		{"meta-models/muse-glimmer-1.5-30b", "bf16-vllm-ppu-810e-dflash2", "PPU-ZW810E", 1, 90, 95574},
		{"meta-models/muse-glimmer-1.5-30b", "bf16-vllm-ppu-810e", "PPU-ZW810E", 1, 90, 95574},
		{"minimaxai/minimax-h3", "nvfp4-vllm-nvidia-blackwell-fasth3-omni-1x", "NVIDIA B200", 1, 30, 31347},
		{"minimaxai/minimax-h3-image", "bf16-vllm-nvidia-hopper-sp4", "NVIDIA H20", 4, 90, 97849},
		{"minimaxai/minimax-h3-image", "bf16-vllm-nvidia-hopper-tp4", "NVIDIA H20", 4, 44, 45512},
		{"minimaxai/minimax-h3-image", "bf16-vllm-nvidia-ampere-tp2", "NVIDIA H20", 2, 72, 77369},
		{"minimaxai/minimax-h3-image", "bf16-vllm-nvidia-ampere-1x-offload", "NVIDIA H20", 1, 78, 81352},
		{"qwen/qwen-image-2.1", "bf16-sglang-nvidia-single-gpu", "NVIDIA H20", 1, 47, 48873},
		{"qwen/qwen3-vl-30b-a3b-instruct", "bf16-vllm-ascend-0639f696", "910B3", 2, 32, 38486},
		{"qwen/qwen3-vl-30b-a3b-instruct", "bf16-vllm-ascend-a3-0639f696", "910C", 2, 32, 38486},
		{"qwen/qwen3.5-122b-a10b-gptq-int4", "int4-vllm-mthreads-s4000-tp4", "MTT S4000", 4, 44, 48236},
		{"qwen/qwen4-35b-a3b", "bf16-sglang-ppu-810e", "PPU-ZW810E", 1, 90, 96377},
		{"qwen/qwen4-35b-a3b", "bf16-sglang-ppu-810e-tp2-1m", "PPU-ZW810E", 2, 90, 96377},
		{"qwen/qwen4-35b-a3b", "bf16-sglang-ppu-810e-mtp", "PPU-ZW810E", 1, 90, 96377},
		{"qwen/qwen4-35b-a3b", "bf16-sglang-ppu-810e-dflash2", "PPU-ZW810E", 1, 90, 96377},
		{"qwen/qwen4-35b-a3b", "w8a8-sglang-ppu-810e-dflash2", "PPU-ZW810E", 1, 90, 96377},
		{"qwen/qwen4-35b-a3b", "w8a8-sglang-ppu-810e-dflash2-tp2-1m", "PPU-ZW810E", 2, 90, 96377},
		{"qwen/qwen4-35b-a3b", "w4a8-vllm-ascend-910b-tp2", "910B3", 2, 60, 65445},
		{"qwen/qwen4-35b-a3b", "w4a8-vllm-ascend-910b-tp2-dflash2", "910B3", 2, 60, 65445},
		{"qwen/qwen4-35b-a3b", "w4a8-vllm-ascend-910c-tp2", "910C", 2, 60, 65445},
		{"qwen/qwen4-35b-a3b", "w4a8-vllm-ascend-910c-tp2-nospec", "910C", 2, 60, 65445},
		{"qwen/qwen4-35b-a3b", "fp8-sglang-hygon-bw-tp2-128k", "BW1000", 2, 63, 65055},
		{"qwen/qwen4-35b-a3b", "w4a8-vllm-hygon-bw-tp2", "BW1000", 2, 63, 65055},
		{"qwen/qwen4-35b-a3b", "fp8-vllm-mthreads-s4000-tp2", "MTT S4000", 2, 44, 48236},
		{"sensenova/sensenova-u1.6-8b-mot", "fp8-vllm-nvidia-ampere-1x", "NVIDIA H20", 1, 22, 23894},
		{"wan-ai/wan2.2-t2v-a14b-diffusers", "bf16-vllm-ascend-910b-32gb-4npu-tp", "910B3", 4, 30, 31858},
		{"zai-org/glm-5.3-flash", "w4a8-sglang-hygon-bw-tp4-eagle", "BW1000", 4, 63, 65055},
	} {
		t.Run(tc.model+"/"+tc.spec, func(t *testing.T) {
			m, s := catalogSpec(t, tc.model, tc.spec)
			gpu := placement.GPU{Vendor: s.GPUs.Vendor, Count: tc.cards, NNodes: 1, MinMemoryGiB: float64(tc.floorGiB) - 1.0/1024}
			rejected, err := placement.Resolve(t.Context(), s.Placement.Resolver, gpu)
			if err != nil || rejected.Reason == "" {
				t.Fatalf("below device floor: %+v, %v", rejected, err)
			}
			if !strings.Contains(rejected.Reason, fmt.Sprintf("%d MiB", tc.defaultMiB)) {
				t.Errorf("missing default budget threshold in %q", rejected.Reason)
			}
			gpu.MinMemoryGiB = float64(tc.floorGiB)
			accepted, err := placement.Resolve(t.Context(), s.Placement.Resolver, gpu)
			if err != nil || accepted.Reason != "" {
				t.Fatalf("device floor must remain selectable: %+v, %v", accepted, err)
			}
			meta, err := json.Marshal(m.ModelConfig)
			if err != nil {
				t.Fatal(err)
			}
			var extra int64
			for _, c := range s.Components {
				if c.Role != "primary" {
					extra += c.WeightBytes
				}
			}
			node := &store.Node{OS: "linux", GPUVendor: s.GPUs.Vendor, RuntimeDriver: "docker", Arch: "amd64", GPUCount: tc.cards}
			if s.GPUs.Vendor == "ascend" {
				node.Arch = "arm64"
			}
			indexes := make([]int, tc.cards)
			for i := range indexes {
				indexes[i] = i
				node.GPUs = append(node.GPUs, store.GPU{Index: i, Vendor: s.GPUs.Vendor, Name: tc.device, MemoryTotal: int64(tc.defaultMiB) << 20})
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
				RuntimeWeightBytes: s.RuntimeWeightBytes, ComponentWeightBytes: extra,
				PlacementResolver: s.Placement.Resolver,
			}
			out := in.Evaluate(st)
			if !out.Result.OK || out.PlacementError != nil || out.Result.Plan == nil || len(out.Result.Plan.GPUIndexes) != tc.cards {
				t.Fatalf("expected %d x %d MiB to fit, result=%+v placement=%v", tc.cards, tc.defaultMiB, out.Result, out.PlacementError)
			}
			for i := range node.GPUs {
				node.GPUs[i].MemoryTotal -= 1 << 20
			}
			under := in.Evaluate(st)
			if under.Result.OK || under.Result.Message.Params["required_bytes"] == nil {
				t.Fatalf("expected a memory refusal 1 MiB below the default boundary, got %+v", under.Result)
			}
		})
	}
}
