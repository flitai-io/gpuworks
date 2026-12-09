package deployment

import (
	"encoding/json"
	"errors"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// RequestExample is how to call deployment dep: the first operation its
// model declares (inferenceapi.ModelContract, in the model's own order), as
// inferenceapi.BuildExample renders it for the deployment's served name -
// the one source of example requests, the playground's too. baseURL is the
// origin the snippets send to ("": the GPUWORKS_URL environment variable the
// playground's snippets read); the API key stays a placeholder either way.
//
// A base URL that is not an http or https origin is a wrong request; a model
// that declares no operation has no request to show, which is the
// deployment's present state.
func RequestExample(dep *store.Deployment, model *store.Model, baseURL string) (inferenceapi.Example, error) {
	var at *inferenceapi.ExampleBaseURL
	if baseURL != "" {
		parsed, err := inferenceapi.ParseExampleBaseURL(baseURL)
		if err != nil {
			return inferenceapi.Example{}, invalid(productError(messages.ErrorDeploymentExampleBaseURLInvalid,
				"base_url must be an http or https origin (scheme and host only)", map[string]any{"max_length": inferenceapi.MaxExampleBaseURLLength}))
		}
		at = &parsed
	}
	contract := RequestCompositionContract(dep, model)
	if len(contract.Operations) == 0 {
		name := ""
		if model != nil {
			name = model.Name
		}
		return inferenceapi.Example{}, conflict(productError(messages.ErrorDeploymentOperationsUndeclared,
			"the deployment's model declares no inference operation", map[string]any{"model": name}))
	}
	operation := contract.Operations[0]
	var (
		example inferenceapi.Example
		err     error
	)
	if at != nil {
		example, err = inferenceapi.BuildExampleAt(operation, dep.ServedName, *at)
	} else {
		example, err = inferenceapi.BuildExample(operation, dep.ServedName)
	}
	if err != nil {
		return inferenceapi.Example{}, internal(errors.Join(errors.New("build the deployment's request example"), err))
	}
	return example, nil
}

// RequestCompositionContract combines the current model operations with the
// per-turn arguments accepted by the runner chosen when the deployment was
// created. This snapshot carries the startup template serving those arguments.
func RequestCompositionContract(dep *store.Deployment, model *store.Model) inferenceapi.Contract {
	contract := inferenceapi.ModelContract(model)
	if dep == nil || dep.TemplateID == 0 {
		return contract
	}
	var template inferenceapi.Contract
	if selected, err := deploy.DecodeCatalogSelection([]byte(dep.CatalogSelectionSnapshot)); err == nil {
		if err := json.Unmarshal(selected.APIContract, &template); err != nil {
			return inferenceapi.WithoutUserTurnKwargs(contract)
		}
	}
	return inferenceapi.WithTemplateUserTurnKwargs(contract, template)
}
