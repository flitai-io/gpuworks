package openclaw

import (
	"encoding/json"
	"gpuworks.ai/cloud-agent/internal/store"
	"strings"
	"testing"
)

func TestCompletedEnvelopeCanContainFailedResponse(t *testing.T) {
	var event ResponseEvent
	if err := json.Unmarshal([]byte(`{"type":"response.completed","response":{"id":"resp_run","status":"failed","error":{"code":"runtime_error","message":"provider rejected Bearer sensitive-token and token=private-value"}}}`), &event); err != nil {
		t.Fatal(err)
	}
	state, reason, terminal := Terminal(event)
	if !terminal || state != "failed" || !strings.Contains(reason, "runtime_error") || strings.Contains(reason, "sensitive-token") || strings.Contains(reason, "private-value") {
		t.Fatalf("incorrect or unsafe terminal result: %s %s", state, reason)
	}
}
func TestUnknownNestedStatusIsNeverSuccessful(t *testing.T) {
	var event ResponseEvent
	_ = json.Unmarshal([]byte(`{"type":"response.completed","response":{"id":"resp_run"}}`), &event)
	state, _, _ := Terminal(event)
	if state != "unknown" {
		t.Fatal("missing nested status was treated as terminal success")
	}
}
func TestErrorSummaryIsBounded(t *testing.T) {
	summary := ErrorSummary(&ResponseError{Code: "runtime_error", Message: strings.Repeat("bounded message ", 1000)}, "failed")
	if len(summary) > 515 {
		t.Fatal("unbounded upstream error exposed")
	}
}

func TestOutputBudgetDoesNotMutateDeploymentSnapshot(t *testing.T) {
	model := store.ModelSnapshot{ContextWindow: 16384, MaxOutputTokens: 4096}
	if budget := OutputBudget(model); budget != 2048 {
		t.Fatalf("16k output budget %d", budget)
	}
	if model.MaxOutputTokens != 4096 {
		t.Fatal("deployment fact changed")
	}
	model.MaxOutputTokens = 1024
	if OutputBudget(model) != 1024 {
		t.Fatal("raised a lower deployment limit")
	}
}
