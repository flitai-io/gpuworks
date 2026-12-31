package seed

import (
	"os/exec"
	"path/filepath"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
)

func TestMinerULogitsProcessorV2(t *testing.T) {
	python := pythonWith(t, "torch", "MinerU Model Runner V2 logits masking was not tested")
	cmd := exec.Command(python, "-B", "test_mineru_logits_processor_v2.py")
	cmd.Dir = filepath.Join("..", "..", "..", "..", "build", "inference-templates", "mineru")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("MinerU V2 processor: %v\n%s", err, output)
	}
}

// MinerU is a remote VLM consumer. A generic document-parser/callable recipe
// would expose the wrong API and leave model acquisition outside the platform.
func TestMinerURemoteVisionRecipe(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range catalog.Models {
		if model.ModelID != "opendatalab/mineru2.5-2509-1.2b" {
			continue
		}
		want := map[string]struct {
			image, processor, asset, runner string
		}{
			"fp16-vllm-nvidia": {
				"gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1",
				"mineru_logits_processor_v2:MinerUNoRepeatNGramLogitsProcessor",
				"assets/mineru-logits-v2.tar.gz", "",
			},
			"fp16-vllm-nvidia-turing": {
				"gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2",
				"mineru_logits_processor:VllmV1NoRepeatNGramLogitsProcessor",
				"assets/mineru-logits.tar.gz", "0",
			},
		}
		for _, spec := range model.Specs {
			expected, ok := want[spec.Name]
			if !ok {
				t.Fatalf("unexpected MinerU recipe %q", spec.Name)
			}
			delete(want, spec.Name)
			if spec.Engine != "vllm" || spec.API == nil {
				t.Fatalf("MinerU must expose its VLM through the managed vLLM runtime")
			}
			if len(spec.Weights.Sources) == 0 || spec.WeightBytes <= 0 {
				t.Fatal("MinerU weights must be acquired and accounted for separately from the image")
			}
			for _, source := range spec.Weights.Sources {
				if source.RepoID != "opendatalab/MinerU2.5-2509-1.2B" || source.Revision == "" {
					t.Fatalf("unexpected unpinned model source: %+v", source)
				}
			}
			if spec.Image != expected.image || !containsArgumentPair(spec.Args, "--logits-processors", expected.processor) {
				t.Fatalf("MinerU recipe %s must pair %s with its compatible processor %s", spec.Name, expected.image, expected.processor)
			}
			if len(spec.Assets) != 1 || spec.Assets[0].File != expected.asset || spec.Assets[0].UnpackTo != spec.Env["PYTHONPATH"] {
				t.Fatal("logits processor must be shipped as a validated offline Python module")
			}
			if value, set := spec.Env["VLLM_USE_V2_MODEL_RUNNER"]; set != (expected.runner != "") || value != expected.runner {
				t.Fatalf("MinerU recipe %s sets an incompatible runner override %q", spec.Name, value)
			}
			if len(spec.API.Operations) != 1 || spec.API.Operations[0].Type != inferenceapi.OperationChat || spec.API.Operations[0].Endpoint != "/v1/chat/completions" {
				t.Fatal("MinerU remote client requires the existing chat-completions gateway")
			}
		}
		if len(want) != 0 {
			t.Fatalf("missing MinerU recipes: %v", want)
		}
		return
	}
	t.Fatal("MinerU remote vision model is missing from the built-in catalog")
}
