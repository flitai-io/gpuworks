package portal

import (
	"encoding/json"
	"errors"

	"gpuworks.ai/cloud-agent/internal/modelbudget"
	"gpuworks.ai/cloud-agent/internal/store"
)

// Hermes' custom provider has no public per-run output budget setting in the
// pinned release. Enforce it at the model gateway, where every tool-loop call
// crosses the same immutable deployment binding. Do not report an ignored
// Agent config key as effective resource control.
func boundHermesOutput(request map[string]json.RawMessage, model store.ModelSnapshot) error {
	budget := modelbudget.Output(model.ContextWindow, model.MaxOutputTokens)
	if budget <= 0 {
		return errors.New("the selected deployment has no verified generation limits")
	}
	keys := []string{}
	for _, name := range []string{"max_tokens", "max_completion_tokens"} {
		raw, ok := request[name]
		if !ok || string(raw) == "null" {
			delete(request, name)
			continue
		}
		var value int
		if json.Unmarshal(raw, &value) != nil || value <= 0 {
			return errors.New("output token limit must be a positive integer")
		}
		budget = min(budget, value)
		keys = append(keys, name)
	}
	if len(keys) == 0 {
		keys = []string{"max_tokens"}
	}
	value, _ := json.Marshal(budget)
	for _, name := range keys {
		request[name] = value
	}
	return nil
}
