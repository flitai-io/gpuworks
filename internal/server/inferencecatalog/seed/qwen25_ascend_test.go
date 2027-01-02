package seed

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
)

func TestQwen25OnePointFiveBHasValidatedA3Profile(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, model := range catalog.Models {
		if model.ModelID != "qwen/qwen2.5-1.5b" {
			continue
		}
		for _, spec := range model.Specs {
			if spec.Name != "bf16-sglang-ascend-a3-qwen25-1p5b" {
				continue
			}
			found = true
			if spec.Engine != "sglang" ||
				spec.Image != "gpuworks/gpuworks-runner:cann9.0-a3-sglang0.5.18-r2" ||
				spec.WeightBytes != 3087467144 ||
				!containsArgumentPair(spec.Args, "--attention-backend", "ascend") ||
				!containsArgumentPair(spec.Args, "--dtype", "bfloat16") {
				t.Fatalf("A3 profile does not preserve the measured runner contract: %+v", spec)
			}
		}
	}
	if !found {
		t.Fatal("qwen/qwen2.5-1.5b has no validated bf16-sglang-ascend-a3-qwen25-1p5b profile")
	}
}

func TestQwen25VL3BAscendContextLeavesRoomForVideoProfiling(t *testing.T) {
	const model = "qwen/qwen2.5-vl-3b-instruct"
	const a2 = "bf16-vllm-ascend-60815434"
	const a3 = "bf16-vllm-ascend-a3-60815434"
	_, original := catalogSpec(t, model, a2)
	_, inherited := catalogSpec(t, model, a3)
	if !slices.Equal(dropArgumentPair(original.Args, "--max-model-len", "32768"), inherited.Args) {
		t.Fatal("910B and 910C launch arguments may only differ by the 910B context default")
	}

	for _, tc := range []struct {
		name, spec string
		raw        map[string]any
		want       string
	}{
		{"910B default", a2, nil, "32768"},
		{"explicit limit", a2, map[string]any{"max_model_len": 8192}, "8192"},
		{"explicit auto", a2, map[string]any{"max_model_len": "auto"}, "auto"},
		{"910C unchanged", a3, nil, "auto"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, spec := catalogSpec(t, model, tc.spec)
			engine, err := deploy.SelectEngine(spec.Engine)
			if err != nil {
				t.Fatal(err)
			}
			mat, err := deploy.Materialize(deploy.MaterializeInput{
				Engine: spec.Engine, EngineVersion: "0.26.0rc1", TemplateArgs: spec.Args, Raw: tc.raw,
				Command: &deploy.EffectiveCommand{InterpretEngineDialect: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
				Engine: engine, Image: spec.Image, APIContract: spec.API, Entrypoint: spec.Entrypoint,
				Params: deploy.Params{Vendor: "ascend", RuntimeDriver: "docker", ModelPath: "/model",
					APIPort: 30000, AssignedGPUs: 1, TensorParallel: 1, NNodes: 1,
					Quick: mat.Quick, TemplateArgs: mat.TemplateResidual},
			})
			if err != nil {
				t.Fatal(err)
			}
			got, _ := deploy.LaunchFlag(launch.Argv, "--max-model-len")
			if got != tc.want {
				t.Fatalf("context length = %q, want %q", got, tc.want)
			}
		})
	}
}
