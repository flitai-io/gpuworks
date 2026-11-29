package portal

import (
	"encoding/json"
	"testing"

	"gpuworks.ai/cloud-agent/internal/store"
)

func TestHermesOutputBudgetUsesDeployedLimits(t *testing.T) {
	model := store.ModelSnapshot{ContextWindow: 16384, MaxOutputTokens: 4096}
	for _, tc := range []struct {
		wire    string
		want    int
		invalid bool
	}{
		{`{}`, 2048, false}, {`{"max_tokens":4000}`, 2048, false}, {`{"max_completion_tokens":1024}`, 1024, false},
		{`{"max_tokens":2000,"max_completion_tokens":1000}`, 1000, false}, {`{"max_tokens":null}`, 2048, false},
		{`{"max_tokens":true}`, 0, true}, {`{"max_tokens":-1}`, 0, true}, {`{"max_tokens":2.5}`, 0, true},
	} {
		var request map[string]json.RawMessage
		_ = json.Unmarshal([]byte(tc.wire), &request)
		err := boundHermesOutput(request, model)
		if (err != nil) != tc.invalid {
			t.Fatal("invalid budget validation", tc.wire, err)
		}
		if tc.invalid {
			continue
		}
		for _, raw := range request {
			var value int
			_ = json.Unmarshal(raw, &value)
			if value != tc.want {
				t.Fatal("ignored effective output cap", tc.wire, value)
			}
		}
	}
	if model.ContextWindow != 16384 || model.MaxOutputTokens != 4096 {
		t.Fatal("generation policy rewrote deployment facts")
	}
}
