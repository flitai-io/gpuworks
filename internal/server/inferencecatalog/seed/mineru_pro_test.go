package seed

import (
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
)

// MinerU 4.5 sends its Standard and Advanced recognition requests to this
// model. The recipe must load the processor that serves the image's default
// runner: selecting the V1 runner here would keep a legacy path alive.
func TestMinerU45RemoteVisionRecipe(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range catalog.Models {
		if model.ModelID != "opendatalab/mineru2.5-pro-2605-1.2b" {
			continue
		}
		if len(model.Specs) == 0 {
			t.Fatal("MinerU2.5-Pro has no deployable recipe")
		}
		for _, spec := range model.Specs {
			if spec.Engine != "vllm" || spec.API == nil {
				t.Fatal("MinerU2.5-Pro must run on the managed vLLM engine")
			}
			if len(spec.Weights.Sources) != 2 || spec.WeightBytes <= 0 {
				t.Fatalf("want pinned Hugging Face and ModelScope weights, got %+v", spec.Weights.Sources)
			}
			for _, source := range spec.Weights.Sources {
				if !strings.EqualFold(source.RepoID, "opendatalab/MinerU2.5-Pro-2605-1.2B") || source.Revision == "" {
					t.Fatalf("unexpected or unpinned model source: %+v", source)
				}
			}
			// vLLM derives 8192 from the model's text_config and refuses to
			// start with a larger --max-model-len.
			if i := slices.Index(spec.Args, "--max-model-len"); i < 0 || i+1 >= len(spec.Args) || spec.Args[i+1] != "8192" {
				t.Fatalf("--max-model-len must be 8192: %v", spec.Args)
			}
			if !slices.Contains(spec.Args, "mineru_logits_processor:MinerULogitsProcessor") {
				t.Fatal("without the processor vLLM ignores MinerU's no_repeat_ngram_size")
			}
			if len(spec.Assets) != 1 || spec.Assets[0].UnpackTo != spec.Env["PYTHONPATH"] {
				t.Fatal("the logits processor must ship as a validated offline Python module")
			}
			if value, set := spec.Env["VLLM_USE_V2_MODEL_RUNNER"]; set {
				t.Fatalf("VLLM_USE_V2_MODEL_RUNNER=%q: the processor supports vLLM's default runner", value)
			}
			if len(spec.API.Operations) != 1 || spec.API.Operations[0].Type != inferenceapi.OperationChat || spec.API.Operations[0].Endpoint != "/v1/chat/completions" {
				t.Fatal("the MinerU client calls the chat completions gateway")
			}
		}
		return
	}
	t.Fatal("MinerU2.5-Pro is missing from the built-in catalog")
}
