package deploy

import (
	"strings"
	"testing"
)

func TestParserWarningsDoNotGuessAboutRebuildsOrOtherEngines(t *testing.T) {
	const ref = "gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1"
	const digest = "sha256:3373f128fe0c52ef43e2056942636cd6ba40756d873d8fbff1205cc5403fa857"
	for _, tc := range []struct {
		engine, image, tool, reasoning string
		fromTemplate, want             bool
	}{
		{EngineVLLM, ref, "qwen4", "", false, true},
		{EngineVLLM, "internal/alias@" + digest, "", "qwen4", false, true},
		{EngineVLLM, ref + "@sha256:ab96ead35fe04742fffb3d2beb84fede8275d309a3db33bc0ce83c1df4015354", "qwen4", "", false, false},
		{EngineVLLM, "mirror.internal:5050/" + ref, "qwen4", "", false, false},
		{EngineVLLM, "QUAY.IO/" + ref, "qwen4", "", false, true},
		{EngineVLLM, "custom/image@" + strings.ToUpper(digest), "qwen4", "", false, true},
		{EngineVLLM, "mirror.internal/" + ref, "qwen4", "", false, false},
		{EngineVLLM, ref + "0", "qwen4", "", false, false},
		{EngineVLLM, ref, "hermes", "", false, false},
		{EngineSGLang, ref, "qwen4", "qwen3", false, false},
		{EngineVLLM, ref, "", "qwen3", true, false},
		{EngineVLLM, ref, "", "qwen3", false, true},
	} {
		var templateReasoning string
		if tc.fromTemplate {
			templateReasoning = "qwen3"
		}
		q := LaunchConfig{ToolCallParser: tc.tool, ReasoningParser: tc.reasoning}
		if got := ParserWarnings(tc.engine, tc.image, q, templateReasoning, true); (len(got) > 0) != tc.want {
			t.Errorf("warnings for %+v: %v", tc, got)
		}
	}
}
