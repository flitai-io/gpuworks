package seed

import (
	"encoding/json"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestQwen3VL30BAscendPlacement(t *testing.T) {
	st, err := store.Open(":memory:", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, tc := range []struct{ spec, small, large string }{
		{"bf16-vllm-ascend-0639f696", "910B4", "910B3"},
		{"bf16-vllm-ascend-a3-0639f696", "910C", "910C"},
	} {
		t.Run(tc.spec, func(t *testing.T) {
			m, s := catalogSpec(t, "qwen/qwen3-vl-30b-a3b-instruct", tc.spec)
			meta, err := json.Marshal(m.ModelConfig)
			if err != nil {
				t.Fatal(err)
			}
			mat, err := deploy.Materialize(deploy.MaterializeInput{Engine: s.Engine, TemplateArgs: s.Args})
			if err != nil {
				t.Fatal(err)
			}
			for _, capacity := range []struct {
				card string
				gib  int64
			}{{tc.small, 32}, {tc.large, 64}} {
				node := &store.Node{GPUVendor: "ascend", Arch: "arm64", RuntimeDriver: "docker", GPUCount: 2}
				for i := range 2 {
					node.GPUs = append(node.GPUs, store.GPU{Index: i, Vendor: "ascend", Name: capacity.card, ArchID: capacity.card, MemoryTotal: capacity.gib << 30})
				}
				for _, selected := range [][]int{nil, {0, 1}} {
					out := (planning.Input{
						Node: node, Engine: s.Engine, GPUIndexes: selected, Quick: mat.Quick,
						Consent:           scheduler.Consent{CardsChosen: len(selected) > 0},
						Model:             &store.Model{Name: m.ModelID, Meta: string(meta), WeightBytes: s.WeightBytes},
						PlacementResolver: s.Placement.Resolver,
					}).Evaluate(st)
					if capacity.gib == 32 {
						rejected := false
						for _, r := range out.Result.Explain.Rejected {
							if r.TP == 2 && r.Reason.Code == scheduler.ReasonPlacementRejected {
								rejected = true
							}
						}
						if out.Result.OK || !rejected {
							t.Errorf("32 GiB must fail placement before the manual memory warning: selected=%v rejected=%+v ok=%v", selected, out.Result.Explain.Rejected, out.Result.OK)
						}
					} else if !out.Result.OK || out.Result.Plan == nil || out.Result.Plan.TP != 2 {
						t.Errorf("64 GiB must fit TP2: selected=%v result=%+v", selected, out.Result)
					}
				}
			}
		})
	}
}
