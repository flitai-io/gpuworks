package seed

import (
	"strings"
	"testing"
)

// The low-latency H200 recipe was measured on 8x H200 SXM with vLLM 0.35.0.
// These facts are what those runs used; changing one means measuring again.
func TestDeepSeekV41Flash1214H200LowLatencyKeepsTheMeasuredRecipe(t *testing.T) {
	_, spec := catalogSpec(t, "deepseek-ai/deepseek-v4.1-flash-1214", "fp4-vllm-nvidia-h200-tp8-dspark")
	if spec.Engine != "vllm" || spec.Image != "gpuworks/gpuworks-runner:cuda13.2-vllm0.35.0-r1" {
		t.Fatalf("engine/image = %s/%s, want the vLLM 0.35.0 runner the runs used", spec.Engine, spec.Image)
	}
	for _, pair := range [][2]string{
		{"--engram-config", `{"cpu_offload":false}`},
		{"--speculative-config", `{"method":"dspark","num_speculative_tokens":7,"draft_sample_method":"probabilistic","rejection_sample_method":"block","enable_adaptive_verification":true}`},
		{"--max-num-seqs", "256"},
		{"--max-num-batched-tokens", "8192"},
	} {
		if !containsArgumentPair(spec.Args, pair[0], pair[1]) {
			t.Errorf("args %v lack %s %s", spec.Args, pair[0], pair[1])
		}
	}
	// An explicit attention backend turns off the Hopper attention that runs a
	// rank's own eight heads; the FP8 draft head was not measured here.
	joined := strings.Join(spec.Args, " ")
	for _, flag := range []string{"--attention-config", "--attention-backend", "--moe-backend", "draft_lm_head_quantization", "--data-parallel-size"} {
		if strings.Contains(joined, flag) {
			t.Errorf("args carry %s", flag)
		}
	}
}
