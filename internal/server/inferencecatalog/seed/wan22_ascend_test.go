package seed

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestWan22AscendOffloadPlacement(t *testing.T) {
	for _, profile := range []struct {
		name       string
		cards, gib int
	}{
		{"bf16-vllm-ascend-910b-32gb-4npu-tp", 4, 32},
		{"bf16-vllm-ascend-910b-64gb-1npu-layerwise", 1, 64},
		{"bf16-vllm-ascend-910b-64gb-2npu-tp", 2, 64},
	} {
		t.Run(profile.name, func(t *testing.T) {
			_, spec := catalogSpec(t, "wan-ai/wan2.2-t2v-a14b-diffusers", profile.name)
			layerwise := slices.Contains(spec.Args, "--enable-layerwise-offload")
			component := slices.Contains(spec.Args, "--enable-cpu-offload")
			if layerwise != (profile.cards == 1) || component != (profile.cards > 1) {
				t.Errorf("unexpected CPU offload mode in %v", spec.Args)
			}
			for _, candidate := range []struct {
				cards, nodes, gib int
				accept            bool
			}{
				{profile.cards, 1, profile.gib, true},
				{profile.cards + 1, 1, profile.gib, false},
				{profile.cards, 2, profile.gib, false},
				{profile.cards, 1, profile.gib / 2, false},
			} {
				gpu := placement.GPU{Count: candidate.cards, NNodes: candidate.nodes, MinMemoryGiB: float64(candidate.gib), Vendor: "ascend"}
				result, err := placement.Resolve(t.Context(), spec.Placement.Resolver, gpu)
				if err != nil || (result.Reason == "") != candidate.accept {
					t.Errorf("placement %+v: result %+v, err %v", gpu, result, err)
					continue
				}
				if candidate.accept {
					// The advertised shape must fit a site with a 90% per-card memory budget.
					limitMiB := int64(candidate.gib) * 1024 * 9 / 10
					if result.Variables["TP_SIZE"] != int64(profile.cards) || result.GPUMemoryMiBPerDevice <= 0 || result.GPUMemoryMiBPerDevice > limitMiB {
						t.Errorf("placement %+v: want TP%d and a reservation within %d MiB, got %+v", gpu, profile.cards, limitMiB, result)
					}
				}
			}
		})
	}
}
