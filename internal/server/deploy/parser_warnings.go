package deploy

import (
	"strings"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

// ParserWarnings checks the effective launch. A custom plugin may supply a
// missing parser, so these diagnostics leave deployment available.
func ParserWarnings(engine, image string, quick LaunchConfig, templateReasoning string, userReasoning bool) []messages.Warning {
	if engine != EngineVLLM {
		return nil
	}
	var out []messages.Warning
	if (quick.ToolCallParser == "qwen4" || quick.ReasoningParser == "qwen4") && missingQwen4Parsers(image) {
		out = append(out, messages.NewWarning(messages.WarningImageParserUnsupported, map[string]any{"image": image, "parser": "qwen4"}))
	}
	if userReasoning && quick.ReasoningParser == "qwen3" && templateReasoning != "qwen3" {
		out = append(out, messages.NewWarning(messages.WarningReasoningParserTokensUnverified, map[string]any{"parser": quick.ReasoningParser}))
	}
	return out
}

// Both the tool and reasoning registries were checked in these releases.
// An explicit content pin takes precedence over the tag.
func missingQwen4Parsers(image string) bool {
	ref, digest, pinned := strings.Cut(strings.TrimSpace(image), "@")
	if pinned {
		digest = strings.ToLower(digest)
		switch digest {
		case "sha256:3373f128fe0c52ef43e2056942636cd6ba40756d873d8fbff1205cc5403fa857", // 0.34.0-r1 amd64
			"sha256:2bc6605febd23ee04e059289f098f85346c403fb43c674df16279ed1aeb7d9ff", // 0.35.0 amd64, r1 and r2
			"sha256:4f8ede6850009b356bbc25ef0844dbde8fe2583d2b754968ce9776eb4b16e55b", // 0.35.0-r2 arm64
			"sha256:626d4b152473e627bf5e90e91e4e37a654e9e3701c27926e89acec55a6cc3c56": // 0.35.0-r2 index
			return true
		}
		return false
	}
	colon := strings.LastIndexByte(ref, ':')
	if colon < 0 {
		return false
	}
	repo, tag := strings.ToLower(ref[:colon]), ref[colon+1:]
	switch tag {
	case "cuda13.0-vllm0.34.0-r1", "cuda13.2-vllm0.35.0-r1", "cuda13.2-vllm0.35.0-r2":
	default:
		return false
	}
	const runner = "gpuworks/gpuworks-runner"
	switch repo {
	case runner, "docker.io/" + runner, "quay.io/" + runner, "swr.cn-southwest-2.myhuaweicloud.com/" + runner:
		return true
	default:
		return false
	}
}
