package seed

import (
	"slices"
	"testing"
)

func TestQwen314BGGUFSelectsOneCheckpoint(t *testing.T) {
	for _, name := range []string{"fp16-sglang-ascend-41226ec8", "fp16-sglang-ascend-a3-41226ec8"} {
		_, spec := catalogSpec(t, "qwen/qwen3-14b-gguf", name)
		if got, count := commandFlagValue(spec.Args, "--model-path"), commandFlagCount(spec.Args, "--model-path"); count != 1 || got != "${MODEL_PATH}/Qwen3-14B-Q4_K_M.gguf" {
			t.Errorf("%s must select exactly one Q4_K_M file, got %d model paths, first %q", name, count, got)
		}
		if name == "fp16-sglang-ascend-a3-41226ec8" && !slices.Contains(spec.Args, "--disable-cuda-graph") {
			t.Error("A3 GGUF profile must run without graph capture")
		}
	}
}
