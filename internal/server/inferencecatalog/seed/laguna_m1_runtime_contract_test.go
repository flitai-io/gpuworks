package seed

import (
	"encoding/json"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
)

func TestLagunaM1FP8KeepsFullAttentionWithStrictWindowValidation(t *testing.T) {
	model, spec := catalogSpec(t, "poolside/laguna-m.1", "fp8-vllm-nvidia-general")
	command := kimiK31ProLaunch(t, spec, nil, deploy.Params{AssignedGPUs: 2, TensorParallel: 2, NNodes: 1})
	if commandFlagCount(command, "--hf-overrides") != 1 {
		t.Fatalf("the checkpoint's zero window would become an invalid None: %v", command)
	}
	var override struct {
		SlidingWindow int64 `json:"sliding_window"`
	}
	if err := json.Unmarshal([]byte(commandFlagValue(command, "--hf-overrides")), &override); err != nil {
		t.Fatal(err)
	}
	if override.SlidingWindow <= 0 || override.SlidingWindow != model.ContextLength {
		t.Fatalf("window = %d, want the full context of %d tokens", override.SlidingWindow, model.ContextLength)
	}
}
