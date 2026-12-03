package seed

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
)

func TestTranslateGemmaUsesOpenAIContentParts(t *testing.T) {
	cases := []struct {
		model, spec string
	}{
		{"google/translategemma-4b-it", "bf16-small-4b-vllm-nvidia-general"},
		{"google/translategemma-4b-it", "bf16-vllm-ppu-10042cb0"},
		{"google/translategemma-27b-it", "bf16-default-vllm-nvidia-general"},
		{"google/translategemma-27b-it", "bf16-vllm-optimized-vllm-nvidia-general"},
		{"google/translategemma-27b-it", "bf16-vllm-ppu-7d10f0b7"},
	}
	for _, tc := range cases {
		t.Run(tc.model+"/"+tc.spec, func(t *testing.T) {
			_, spec := catalogSpec(t, tc.model, tc.spec)
			engine, err := deploy.SelectEngine(spec.Engine)
			if err != nil {
				t.Fatal(err)
			}
			input := builtinLaunchInput(engine, spec.GPUs.Vendor, spec,
				launchOption{runtimeDriver: proto.RuntimePreferenceDocker}, 1, 1, nil)
			launch, err := deploy.ResolveLaunch(input)
			if err != nil {
				t.Fatal(err)
			}
			path := "/tmp/gpuworks-translategemma-chat.jinja"
			if tc.spec == "bf16-vllm-optimized-vllm-nvidia-general" {
				path = "/tmp/gpuworks-translategemma-text-only.jinja"
			}
			if !containsArgumentPair(launch.Argv, "--chat-template-content-format", "openai") ||
				!containsArgumentPair(launch.Argv, "--chat-template", path) ||
				launch.PreStartScript == "" || launch.Env["TRANSLATEGEMMA_MODEL_PATH"] != deploy.DefaultModelMount {
				t.Fatalf("the launch must normalize OpenAI messages with the checkpoint's template: %+v", launch)
			}
			disableImages := containsArgumentPair(launch.Argv, "--limit-mm-per-prompt", `{"image":0}`)
			if disableImages != (tc.spec == "bf16-vllm-optimized-vllm-nvidia-general") {
				t.Fatalf("unexpected image restriction in %s: %v", tc.spec, launch.Argv)
			}
		})
	}
}
