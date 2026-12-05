package cubesandbox

import (
	"encoding/json"
	"testing"
)

func TestForegroundToolPolicyWireContract(t *testing.T) {
	raw, err := json.Marshal(struct {
		Tools toolsConfig `json:"tools"`
	}{Tools: foregroundTools()})
	if err != nil {
		t.Fatal(err)
	}
	const expected = `{"tools":{"profile":"coding","allow":["read","write","edit","exec"],"deny":["process","sessions_spawn","sessions_yield","subagents","sessions_send"]}}`
	if string(raw) != expected {
		t.Fatalf("foreground tool policy wire contract: %s", raw)
	}
	// Every config gets its own deny list; callers cannot change future policies.
	first := foregroundTools()
	first.Deny[0] = "exec"
	first.Allow[0] = "cron"
	if foregroundTools().Deny[0] != "process" {
		t.Fatal("tool policy shares mutable configuration")
	}
	if foregroundTools().Allow[0] != "read" {
		t.Fatal("tool allow list shares mutable configuration")
	}
}

func TestAgentContextMarginWireContract(t *testing.T) {
	deployment := Deployment{Model: "qwen3-8b", ContextWindow: 16384, MaxTokens: 2048}
	raw, err := json.Marshal(agentsConfig{Defaults: workspaceAgentDefaults(deployment)})
	if err != nil {
		t.Fatal(err)
	}
	const expected = `{"defaults":{"workspace":"/workspace","model":{"primary":"gpuworks/qwen3-8b"},"contextTokens":15872,"compaction":{"reserveTokens":2560,"reserveTokensFloor":2560,"keepRecentTokens":2048}}}`
	if string(raw) != expected {
		t.Fatalf("agent context wire contract: %s", raw)
	}
	if deployment.ContextWindow != 16384 || deployment.MaxTokens != 2048 {
		t.Fatal("agent margin changed deployment model facts")
	}
	modelWire, err := json.Marshal(workspaceModelConfig(deployment))
	if err != nil {
		t.Fatal(err)
	}
	const expectedModel = `{"id":"qwen3-8b","name":"qwen3-8b","reasoning":false,"input":["text"],"contextWindow":16384,"maxTokens":2048,"compat":{"supportsUsageInStreaming":true}}`
	if string(modelWire) != expectedModel {
		t.Fatalf("actual model budget/usage wire contract: %s", modelWire)
	}
	if got := workspaceAgentDefaults(Deployment{ContextWindow: 65536}).ContextTokens; got != 65024 {
		t.Fatalf("margin must follow actual deployment context: %d", got)
	}
	if workspaceAgentDefaults(Deployment{ContextWindow: 65536}).Compaction != nil {
		t.Fatal("small-context compaction policy applied to a larger deployment")
	}
	if got := workspaceAgentDefaults(Deployment{ContextWindow: 256}).ContextTokens; got != 1 {
		t.Fatalf("context cap must remain positive: %d", got)
	}
}
