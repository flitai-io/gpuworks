package seed

import (
	"encoding/json"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
)

const translateGemmaTemplatePath = "/tmp/gpuworks-translategemma.jinja"

func TestNVIDIATranslateGemmaLaunchUsesCheckpointAdapter(t *testing.T) {
	cases := []struct {
		model, spec string
	}{
		{"google/translategemma-4b-it", "bf16-small-4b-vllm-nvidia-general"},
		{"google/translategemma-27b-it", "bf16-default-vllm-nvidia-general"},
		{"google/translategemma-27b-it", "bf16-vllm-optimized-vllm-nvidia-general"},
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
			actualTemplate, _ := deploy.LaunchFlag(launch.Argv, "--chat-template")
			if !containsArgumentPair(launch.Argv, "--chat-template-content-format", "openai") ||
				actualTemplate != translateGemmaTemplatePath ||
				launch.PreStartScript == "" || launch.Env["TRANSLATEGEMMA_MODEL_PATH"] != deploy.DefaultModelMount {
				t.Fatalf("the launch must normalize OpenAI messages with the checkpoint's template: %+v", launch)
			}
			if _, imageDisabled := deploy.VLLMInputRestrictions(launch.Argv); imageDisabled {
				t.Fatalf("Google weights support image input in %s: %v", tc.spec, launch.Argv)
			}
		})
	}
}

// checkTranslateGemmaPPUTemplate keeps the published native PPU launches
// pinned while the independently reviewed PPU adapter lands. The adapted
// launches must use the same path as NVIDIA and declare their own request
// composition. Other models retain the normal functional-argument check.
func checkTranslateGemmaPPUTemplate(t *testing.T, model string, spec inferencecatalog.InferenceSpec) bool {
	t.Helper()
	const format = "--chat-template-content-format"
	var nativeArgs, adaptedArgs []string
	switch model + "/" + spec.Name {
	case "google/translategemma-4b-it/bf16-vllm-ppu-10042cb0":
		nativeArgs = []string{"--trust-remote-code", format, "openai"}
		adaptedArgs = slices.Clone(nativeArgs)
	case "google/translategemma-27b-it/bf16-vllm-ppu-7d10f0b7":
		nativeArgs = []string{"--trust-remote-code", "--skip-mm-profiling"}
		adaptedArgs = append(slices.Clone(nativeArgs), format, "openai")
	default:
		return false
	}
	if spec.PreStartScript != "" || len(spec.Env) != 0 || spec.API == nil || len(spec.API.Operations) != 1 {
		t.Errorf("%s must retain its PPU launch and one chat operation", spec.Name)
		return true
	}
	op := spec.API.Operations[0]
	if op.Type != inferenceapi.OperationChat || op.Endpoint != "/v1/chat/completions" || op.Mode != "stream" {
		t.Errorf("%s invalid PPU chat operation: %+v", spec.Name, op)
	}
	// Check the request declaration on the wire so both the released operation
	// type and the per-turn composition in the PPU change can be verified.
	var request struct {
		Turn *struct {
			List   string   `json:"list"`
			Fields []string `json:"fields"`
		} `json:"user_turn_kwargs"`
	}
	encoded, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &request); err != nil {
		t.Fatal(err)
	}
	if slices.Equal(spec.Args, nativeArgs) {
		if len(spec.PreStartArgv) != 0 || len(op.RequestDefaults) != 0 || request.Turn != nil {
			t.Errorf("%s published native PPU launch gained adapter settings", spec.Name)
		}
		return true
	}
	adaptedArgs = append(adaptedArgs, "--chat-template", translateGemmaTemplatePath)
	if !slices.Equal(spec.Args, adaptedArgs) {
		t.Errorf("%s PPU launch = %v, want %v or %v", spec.Name, spec.Args, nativeArgs, adaptedArgs)
	}
	if args := spec.PreStartArgv; len(args) != 5 || args[0] != "python3" || args[1] != "-c" ||
		args[2] == "" || args[3] != "${MODEL_PATH}" || args[4] != translateGemmaTemplatePath {
		t.Errorf("%s does not generate the PPU template from the mounted model", spec.Name)
	}
	pair, _ := op.RequestDefaults["chat_template_kwargs"].(map[string]any)
	if len(op.RequestDefaults) != 1 || len(pair) != 2 || pair["source_lang_code"] != "en" || pair["target_lang_code"] != "es" ||
		request.Turn == nil || request.Turn.List != "translation_languages" ||
		!slices.Equal(request.Turn.Fields, []string{"source_lang_code", "target_lang_code"}) {
		t.Errorf("%s does not declare the adapted PPU language defaults and per-turn fields", spec.Name)
	}
	return true
}
