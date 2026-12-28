package seed

import (
	"slices"
	"testing"
)

func TestInternS1MiniFP8LaunchUsesOfflineTokenizer(t *testing.T) {
	const id = "internlm/intern-s1-mini"
	_, fp8 := catalogSpec(t, id, "fp8-sglang-nvidia-general")
	_, bf16 := catalogSpec(t, id, "bf16-sglang-nvidia-general")
	if len(fp8.Components) != 2 {
		t.Fatalf("offline FP8 needs its checkpoint and a local Transformers 5 tokenizer, got %d components", len(fp8.Components))
	}
	primary, tokenizer := fp8.Components[0], fp8.Components[1]
	if primary.Role != "primary" || primary.MountPath != "/model" || primary.Weights.Quantization != "fp8" || !slices.Equal(primary.Weights.Sources, fp8.Weights.Sources) || primary.WeightBytes != fp8.WeightBytes {
		t.Errorf("FP8 weights must remain the model: %+v", primary)
	}
	if tokenizer.Role != "auxiliary" || tokenizer.MountPath != "/models/tokenizer" || !slices.Equal(tokenizer.Weights.Sources, bf16.Weights.Sources) || tokenizer.WeightBytes != bf16.WeightBytes {
		t.Errorf("expected the pinned, compatible tokenizer from the BF16 checkpoint: %+v", tokenizer)
	}
	if commandFlagValue(fp8.Args, "--tokenizer-path") != tokenizer.MountPath || !slices.Contains(fp8.Args, "--trust-remote-code") {
		t.Errorf("the engine must load the declared local tokenizer code offline: %v", fp8.Args)
	}
}
