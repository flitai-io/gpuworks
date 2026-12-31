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

func TestCatalogDeviceMemoryBudgets(t *testing.T) {
	st, err := store.Open(":memory:", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const glm = "zai-org/glm-5.3-flash"
	const qwen = "qwen/qwen3.8-flash-next"
	for _, tc := range []struct {
		model, spec, gpu string
		n, mib, smallMiB int
	}{
		{glm, "w8a8-vllm-910c-stock-graph-8npu", "910C", 8, 65536, 65535},
		{glm, "w8a8-vllm-910c-stock-graph-16npu", "910C", 16, 65536, 65535},
		{glm, "w8a8-vllm-910c-dflash5-16npu", "910C", 16, 65536, 65535},
		{glm, "w8a8-sglang-hygon-bw-tp8-dflash2", "BW1000", 8, 65536, 62 * 1024},
		{qwen, "fp8-vllm-mthreads-s4000-tp8", "MTT S4000", 8, 48 * 1024, 43 * 1024},
		{qwen, "w4a8-vllm-hygon-k100ai-tp4-ep4", "K100_AI", 4, 65520, 62 * 1024},
		{"deepseek-ai/deepseek-v4.1-flash-1214", "fp8-sglang-ppu-m890p-dp8-dspark-1m", "ZW-M890P", 8, 129740, 125 * 1024},
	} {
		t.Run(tc.spec, func(t *testing.T) {
			m, s := catalogSpec(t, tc.model, tc.spec)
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
			node := &store.Node{OS: "linux", GPUVendor: s.GPUs.Vendor, RuntimeDriver: "docker", Arch: "amd64", GPUCount: tc.n}
			if s.GPUs.Vendor == "ascend" {
				node.Arch = "arm64"
			}
			ids := make([]int, tc.n)
			for i := range ids {
				ids[i] = i
				node.GPUs = append(node.GPUs, store.GPU{Index: i, Vendor: s.GPUs.Vendor, Name: tc.gpu, MemoryTotal: int64(tc.mib) << 20})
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
				Node: node, Engine: s.Engine, GPUIndexes: ids,
				Model: &store.Model{Name: m.ModelID, Meta: string(meta), WeightBytes: s.WeightBytes},
				Quick: mat.Quick, Parallel: parallelism.Spec{DP: dp},
				ExpertParallel:     deploy.ExpertParallelAcrossReplicas(s.Engine, s.Args, nil),
				RuntimeWeightBytes: s.RuntimeWeightBytes, ComponentWeightBytes: extra,
				PlacementResolver: s.Placement.Resolver,
			}
			out := in.Evaluate(st)
			if !out.Result.OK || out.PlacementError != nil || out.Result.Plan == nil || len(out.Result.Plan.GPUIndexes) != tc.n {
				t.Fatalf("expected %d x %d MiB to fit, result=%+v placement=%v", tc.n, tc.mib, out.Result, out.PlacementError)
			}
			// Check the least capable device, not the node average.
			node.GPUs[0].MemoryTotal = int64(tc.smallMiB) << 20
			if in.Evaluate(st).Result.OK {
				t.Fatalf("accepted a %d MiB device", tc.smallMiB)
			}
			node.GPUs[0].MemoryTotal = int64(tc.mib) << 20
			in.Quick.GPUMemUtil = 0.2
			if in.Evaluate(st).Result.OK {
				t.Fatal("accepted insufficient per-device budget")
			}
		})
	}
}
