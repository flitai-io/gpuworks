package seed

import (
	"strings"
	"testing"
)

// Ada and newer take the SGLang profile.
func TestDevstralSmallCoversAmpere(t *testing.T) {
	_, spec := catalogSpec(
		t,
		"mistralai/devstral-small-2-24b-instruct-2512",
		"fp8-vllm-nvidia-a100",
	)
	if spec.Engine != "vllm" || spec.Image != "gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2" {
		t.Fatalf("runtime=%s image=%q, want the vLLM 0.31 runner", spec.Engine, spec.Image)
	}
	if spec.GPUs.Vendor != "nvidia" || spec.GPUs.CC != "8.0..8.6" || spec.GPUs.Name != "" {
		t.Fatalf("gpus=%+v, want every Ampere card", spec.GPUs)
	}
	// The repository holds the weights twice; vLLM loads the model-* shards.
	if spec.RuntimeWeightBytes != 25793059408 {
		t.Fatalf("runtime_weight_bytes=%v", spec.RuntimeWeightBytes)
	}
	if spec.Weights.Quantization != "fp8" {
		t.Fatalf("quantization=%q, want fp8", spec.Weights.Quantization)
	}
	args := strings.Join(spec.Args, " ")
	for _, want := range []string{
		"--enforce-eager",
		"--max-model-len 32768",
		"--enable-auto-tool-choice",
		"--tool-call-parser mistral",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("launch arguments do not contain %q: %v", want, spec.Args)
		}
	}
}
