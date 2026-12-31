package seed

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

// InternVL3.5-8B on one NVIDIA card. vLLM profiles the largest input the model
// accepts before it sizes the KV cache; with video input left on that is a
// video filling the whole context, and a 24 GiB card then has no memory left:
// the engine exits with "Cannot auto-fit max_model_len: not enough GPU memory
// available to serve even a single token". The spec turns video input off
// (it declares text and image only) and states what one card must hold.
//
// The capacities below are what nvidia-smi reports for real cards; whether the
// engine started on each was measured with vLLM 0.30.0 and video input off,
// on an H20-3e held to that card's 0.9 budget.
func TestInternVL35RunsOnOneCardFrom22GiB(t *testing.T) {
	model, spec := catalogSpec(t, "opengvlab/internvl3_5-8b", "bf16-vllm-nvidia-general")

	index := slices.Index(spec.Args, "--limit-mm-per-prompt")
	if index < 0 || index+1 >= len(spec.Args) {
		t.Fatalf("args %v do not bound the multimodal profile with --limit-mm-per-prompt", spec.Args)
	}
	var limits map[string]int
	if err := json.Unmarshal([]byte(spec.Args[index+1]), &limits); err != nil {
		t.Fatalf("--limit-mm-per-prompt %q: %v", spec.Args[index+1], err)
	}
	if count, stated := limits["video"]; !stated || count != 0 {
		t.Errorf("--limit-mm-per-prompt %v leaves video input on: the start-up profile then takes 5.1 GiB instead of 1.95 GiB", limits)
	}
	if count, stated := limits["image"]; stated && count == 0 {
		t.Errorf("--limit-mm-per-prompt %v turns image input off, which the model declares (%v)", limits, model.InputModalities)
	}
	if slices.Contains(model.InputModalities, "video") {
		t.Errorf("the model declares video input (%v) while the spec turns it off", model.InputModalities)
	}

	share := deploy.DefaultGPUMemUtil(spec.Engine)
	cases := []struct {
		card        string
		capacityMiB int64
		starts      bool
	}{
		{"RTX 4000 Ada 20 GB", 20475, false}, // 0.9 GiB short of the 19.2 GiB held besides the KV cache
		{"L4 / A10G 24 GB", 23034, true},     // fitted 6576 tokens
		{"RTX 4090 24 GB", 24564, true},      // fitted 16448 tokens
		{"RTX 5090 32 GB", 32607, true},      // the model's 40960 tokens
		{"H20-3e", 143771, true},
	}
	for _, tc := range cases {
		got, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
			Count: 1, Vendor: spec.GPUs.Vendor, MinMemoryGiB: float64(tc.capacityMiB) / 1024,
		})
		if err != nil {
			t.Fatalf("%s: %v", tc.card, err)
		}
		if accepted := got.Reason == ""; accepted != tc.starts {
			t.Errorf("%s (%d MiB): accepted=%v (reason %q), want %v", tc.card, tc.capacityMiB, accepted, got.Reason, tc.starts)
			continue
		}
		if !tc.starts {
			continue
		}
		// The gate and admission are passed separately: a whole card offers
		// its default share, and the stated requirement has to fit in it or
		// the card the resolver accepted is refused by the scheduler.
		if offered := int64(float64(tc.capacityMiB) * share); got.GPUMemoryMiBPerDevice > offered {
			t.Errorf("%s: resolver accepts the card but states %d MiB, above the %d MiB the card offers at %.2f", tc.card, got.GPUMemoryMiBPerDevice, offered, share)
		}
		// 16.84 GiB of weights and runtime, 1.95 GiB of activations and
		// 0.44 GiB of CUDA graphs are held before the KV cache gets anything.
		const heldMiB = 19692
		if got.GPUMemoryMiBPerDevice < heldMiB {
			t.Errorf("%s: resolver states %d MiB, below the %d MiB the engine holds besides the KV cache", tc.card, got.GPUMemoryMiBPerDevice, heldMiB)
		}
	}

	// Several cards are left as they were: no requirement is stated, so the
	// scheduler keeps its own per-card estimate for the tensor-parallel split.
	got, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
		Count: 2, Vendor: spec.GPUs.Vendor, MinMemoryGiB: 16,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Reason != "" || got.GPUMemoryMiBPerDevice != 0 {
		t.Errorf("two cards: reason %q, requirement %d MiB; want neither", got.Reason, got.GPUMemoryMiBPerDevice)
	}
}
