package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func (a *apiHandlers) playgroundModels(w http.ResponseWriter, r *http.Request) {
	catalog := dto.PlaygroundCatalog{
		Models:        []dto.PlaygroundModel{},
		Parameters:    playgroundParameters(),
		StreamOptions: playgroundStreamOptions(),
		HTMLPreview:   dto.PlaygroundHTMLPreview{AllowNetwork: a.d.Store.SecurityPolicy().PlaygroundPreviewNetwork},
	}

	// The caller's tenant's deployments only (ADR 0099 decision 6).
	tenant := a.inTenant(r)
	deps, err := tenant.ListDeployments()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	type deploymentCandidate struct {
		deployment *store.Deployment
		instances  []store.Instance
		score      int
	}
	candidates := make([]deploymentCandidate, 0, len(deps))
	byServedName := make(map[string]int, len(deps))
	for i := range deps {
		dep := &deps[i]
		if dep.State != store.DeployActive || strings.TrimSpace(dep.ServedName) == "" {
			continue
		}
		instances, _ := tenant.InstancesForDeployment(dep.ID)
		candidate := deploymentCandidate{deployment: dep, instances: instances, score: playgroundDeploymentScore(instances)}
		if index, exists := byServedName[dep.ServedName]; exists {
			// ListDeployments is newest-first. Keep that deterministic fallback,
			// but never let a replacement that is still starting hide the
			// rollout which is already serving (or sleeping and can be woken).
			if candidate.score > candidates[index].score {
				candidates[index] = candidate
			}
			continue
		}
		byServedName[dep.ServedName] = len(candidates)
		candidates = append(candidates, candidate)
	}
	for _, candidate := range candidates {
		// The page treats catalog length as the number of available models.
		// Score 0 cannot serve and cannot be woken, so a failed deployment
		// or one that is still starting must not be counted.
		if candidate.score == 0 {
			continue
		}
		dep := candidate.deployment
		model, err := a.d.Store.GetModel(dep.ModelID)
		if err != nil {
			continue
		}
		modelView := a.modelDTO(model, false)
		// The page offers a wake exactly when the gateway refuses every request
		// of the deployment for sleep, which is what score 1 means: at least one
		// instance fills a replica, and every one of them is asleep. A
		// deployment some of whose replicas are awake is served by them, so it
		// needs no wake.
		sleeping := candidate.score == 1
		contract := inferenceapi.ResolveDeploymentContract(a.d.Store, dep)
		contract = inferenceapi.WithTemplateSpeechExamples(a.d.Store, dep, contract)
		contract.Operations = omitUnservedTranscription(contract.Operations, candidate.instances)
		if len(contract.Operations) == 0 {
			// An explicitly empty or invalid model operation configuration has no
			// callable Playground entry. Do not synthesize Chat as a fallback.
			continue
		}
		hasChat := false
		for _, operation := range contract.Operations {
			if operation.Type == inferenceapi.OperationChat {
				hasChat = true
				break
			}
		}
		var unsupportedStreamOptions []string
		if hasChat && !playgroundContinuousUsage(dep, candidate.instances, candidate.score) {
			unsupportedStreamOptions = []string{playgroundContinuousUsageOption}
		}
		catalog.Models = append(catalog.Models, dto.PlaygroundModel{
			ID: dep.ServedName, Label: dep.ServedName, Operations: playgroundOperations(contract, dep.ServedName),
			InputModalities: modelView.InputModalities, ContextLength: model.ContextLength,
			Sleeping: sleeping, WakesOnRequest: sleeping && planning.RequestWakes(dep, candidate.instances), DeploymentID: dep.ID, TemplateID: dep.TemplateID, TemplateSpecSource: dep.TemplateSpecSource, TemplateSpecName: dep.TemplateSpecName, PublicDataPlane: true,
			RequestPriority: true, PriorityScheduling: dep.PriorityScheduling,
			UnsupportedStreamOptions: unsupportedStreamOptions,
			ExtraParameterPresets:    playgroundPresets(playgroundThinkingSwitchFor(dep.Engine, dep.ServedName, model, hasChat)),
		})
	}

	writeJSON(w, http.StatusOK, catalog)
}

// The extension belongs to the server launched by this spec. The same
// registered weights can serve different chat dialects at the same time.
func playgroundContinuousUsage(dep *store.Deployment, instances []store.Instance, score int) bool {
	selection, err := deploy.DecodeCatalogSelection([]byte(dep.CatalogSelectionSnapshot))
	var contract inferenceapi.Contract
	if err != nil || selection.Engine != dep.Engine || json.Unmarshal(selection.APIContract, &contract) != nil ||
		contract.ChatContinuousUsageStats == nil || *contract.ChatContinuousUsageStats {
		return true
	}
	// An edit may leave old replicas serving. Send only options accepted by
	// every possible recipient, including replicas a wake would reactivate.
	for i := range instances {
		if playgroundInstanceScore(&instances[i]) == score && selection.UsesValidatedImage(instances[i].Image) {
			return false
		}
	}
	return true
}

// playgroundDeploymentScore ranks a deployment's instances for the catalog: 2
// when one of them can answer now, 1 when they all sleep (the page offers a
// wake), 0 when none could serve whatever happens (a failed or starting
// deployment is not a model the page lists). Sleep here is the gateway's
// judgement, so a replica under a sleep order it has not carried out yet is
// not counted as able to answer.
func playgroundDeploymentScore(instances []store.Instance) int {
	score := 0
	for i := range instances {
		score = max(score, playgroundInstanceScore(&instances[i]))
		if score == 2 {
			break
		}
	}
	return score
}

func playgroundInstanceScore(instance *store.Instance) int {
	if instance.State != proto.InstRunning || instance.Headless || instance.APIPort <= 0 {
		return 0
	}
	if planning.InstanceAsleep(instance) {
		return 1
	}
	return 2
}

func playgroundOperations(contract inferenceapi.Contract, model string) []dto.PlaygroundOperation {
	result := make([]dto.PlaygroundOperation, 0, len(contract.Operations))
	for _, operation := range contract.Operations {
		definition, ok := inferenceapi.Lookup(operation.Type)
		if !ok {
			continue
		}
		operationView := dto.PlaygroundOperation{
			RequestDefaults: operation.RequestDefaults, Inputs: append([]inferenceapi.InputField{}, operation.Inputs...),
			PrimaryInputs: definition.PrimaryInputs, Discovery: definition.Discovery,
			Type: operation.Type, Endpoint: operation.Endpoint, Mode: operation.Mode,
			RequestEncoding:  operation.RequestEncoding,
			RequestEncodings: definition.RequestEncodings, Renderer: definition.Renderer,
			Response: definition.Response, Async: definition.Async,
			ExampleInput:       operation.ExampleInput,
			MaxReferenceImages: operation.ReferenceImageLimit(),
		}
		if example, err := inferenceapi.BuildExample(operation, model); err == nil {
			operationView.Example = &example
		}
		result = append(result, operationView)
	}
	return result
}

// omitUnservedTranscription drops openai.audio.transcribe when a running
// replica has published an OpenAPI document that does not list
// /v1/audio/transcriptions. An unknown observation leaves the declared
// contract unchanged.
func omitUnservedTranscription(operations []inferenceapi.Operation, instances []store.Instance) []inferenceapi.Operation {
	known, present := false, false
	for _, instance := range instances {
		if instance.Headless || instance.State != proto.InstRunning || instance.TranscriptionServed == nil {
			continue
		}
		known = true
		present = present || *instance.TranscriptionServed
	}
	if !known || present {
		return operations
	}
	kept := make([]inferenceapi.Operation, 0, len(operations))
	for _, operation := range operations {
		if operation.Type == inferenceapi.OperationAudioTranscribe {
			continue
		}
		kept = append(kept, operation)
	}
	return kept
}
