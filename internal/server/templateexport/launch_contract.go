package templateexport

import (
	"encoding/json"

	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
)

// LaunchedAPIContract combines the captured instance operations with the
// selected template's metadata. The template owns per-turn arguments and
// their default values, even when the instance stored only model operations.
func LaunchedAPIContract(raw json.RawMessage, selected *inferenceapi.Contract) (*inferenceapi.Contract, error) {
	var launched *inferenceapi.Contract
	if selected != nil {
		contract := *selected
		// Decode operations into fresh elements so a changed operation cannot
		// inherit fields from a different operation at the same slice index.
		contract.Operations = nil
		launched = &contract
	}
	if err := json.Unmarshal(raw, &launched); err != nil {
		return nil, err
	}
	if launched != nil && selected != nil {
		*launched = inferenceapi.WithTemplateUserTurnKwargs(*launched, *selected)
	}
	return launched, nil
}
