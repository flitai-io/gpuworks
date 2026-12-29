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
	const pleBytes = 128 * 2_500_012 * 160 * 2
	st, err := store.Open(":memory:", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, name := range []string{"int8-vllm-910b-tp4", "int8-vllm-910b-tp4-mtp"} {
		t.Run(name, func(t *testing.T) {
			m, s := catalogSpec(t, "qwen/qwen3.8-flash-next", name)
			meta, err := json.Marshal(m.ModelConfig)
			if err != nil {
				t.Fatal(err)
			}
			node := &store.Node{GPUVendor: "ascend", Arch: "arm64", RuntimeDriver: "docker", GPUCount: 4}
			for i := range 4 {
				node.GPUs = append(node.GPUs, store.GPU{Index: i, Vendor: "ascend", Name: "910B3", ArchID: "910B3", MemoryTotal: 64 << 30})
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
				Node: node, Engine: s.Engine,
				Model: &store.Model{Name: m.ModelID, Meta: string(meta), WeightBytes: s.WeightBytes},
				Quick: mat.Quick, Parallel: parallelism.Spec{DP: dp},
				ExpertParallel:     deploy.ExpertParallelAcrossReplicas(s.Engine, s.Args, nil),
				RuntimeWeightBytes: s.RuntimeWeightBytes, PlacementResolver: s.Placement.Resolver,
				EngramInHostMemory: deploy.EngramTablesStatedInHostMemory(s.Engine, s.Args, nil),
			}
			out := in.Evaluate(st)
			if !out.Result.OK || out.Result.Plan == nil || len(out.Result.Plan.GPUIndexes) != 4 {
				t.Fatalf("expected four 64 GiB NPUs to fit: %+v", out.Result.Explain.Rejected)
			}
			if !in.EngramInHostMemory || s.WeightBytes != 245_413_330_966 || s.RuntimeWeightBytes != s.WeightBytes-pleBytes || out.Breakdown.CPUOffloadBytesPerGPU != 0 {
				t.Fatalf("PLE weights must be deducted exactly once: host=%t disk=%d runtime=%d extra deduction=%d", in.EngramInHostMemory, s.WeightBytes, s.RuntimeWeightBytes, out.Breakdown.CPUOffloadBytesPerGPU)
			}
		})
	}
}
