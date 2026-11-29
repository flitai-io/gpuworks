package openclaw

import (
	"gpuworks.ai/cloud-agent/internal/modelbudget"
	"gpuworks.ai/cloud-agent/internal/store"
)

// The fixed upstream 2026.5.7 context-window guard has a 4000-token
// hard floor. This uses deployed limits, never the model's theoretical limit.
func ModelAvailability(m store.ModelSnapshot) (bool, string) {
	if !m.Ready {
		return false, m.UnavailableReason
	}
	if m.ContextWindow < 4000 {
		return false, "OpenClaw 2026.5.7 requires a deployed context window of at least 4000 tokens"
	}
	if m.MaxOutputTokens <= 0 {
		return false, "the deployed maximum output token limit is not known"
	}
	return true, ""
}
func Models(models []store.ModelSnapshot) []store.ModelSnapshot {
	out := append([]store.ModelSnapshot(nil), models...)
	for i := range out {
		out[i].Ready, out[i].UnavailableReason = ModelAvailability(out[i])
	}
	return out
}

const GatewayRPCTimeoutMS = 60000
const GatewayCommandTimeoutSeconds = 75

// OutputBudget leaves space for the pinned coding prompt and tool history on
// 16k deployments. The immutable deployment limit remains a separate fact.
func OutputBudget(model store.ModelSnapshot) int {
	return modelbudget.Output(model.ContextWindow, model.MaxOutputTokens)
}
