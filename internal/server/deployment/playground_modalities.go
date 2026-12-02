package deployment

import (
	"encoding/json"
	"slices"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// PlaygroundInputModalities intersects the model declaration with the limits
// on replicas that can serve it. An undeclared model retains the Playground's
// legacy attachment support for every input the launch did not disable.
func PlaygroundInputModalities(dep *store.Deployment, declared string, instances []store.Instance, sleeping bool) []string {
	var modalities []string
	if json.Unmarshal([]byte(declared), &modalities) != nil || len(modalities) == 0 {
		modalities = nil
	}
	if dep.Engine != deploy.EngineVLLM || len(modalities) == 1 && modalities[0] == "text" {
		return modalities
	}
	selection := translateGemmaSelection(dep)
	for i := range instances {
		in := &instances[i]
		if in.State != proto.InstRunning || in.Headless || in.APIPort <= 0 {
			continue
		}
		desired, err := in.DesiredState()
		if err != nil || !sleeping && (in.SleepLevel > 0 || desired.DesiredSleep > 0) {
			continue
		}
		args := playgroundEngineArgs(desired.ResolvedLaunch)
		if textOnlyChatTemplate(selection, args) {
			if modalities == nil {
				return []string{"text"}
			}
			return slices.DeleteFunc(modalities, func(value string) bool { return value != "text" })
		}
		if deploy.VLLMImageInputDisabled(args) {
			if modalities == nil {
				modalities = []string{"text", "audio", "video"}
			} else {
				modalities = slices.DeleteFunc(modalities, func(value string) bool { return value == "image" })
			}
			if selection == nil {
				return modalities
			}
		}
	}
	return modalities
}

func playgroundEngineArgs(launch proto.ResolvedLaunch) []string {
	// Older structured launches omit command_mode. Image-entry launches also
	// carry their engine flags directly in argv.
	if launch.CommandMode == "" || launch.CommandMode == string(deploy.CommandImageEntry) {
		return launch.Argv
	}
	return deploy.LaunchEngineArgs(deploy.EngineVLLM, launch)
}

// translateGemmaSelection returns the selected optimized profile's snapshot.
// Its sources shipped different native templates before the catalog supplied
// a text-only adapter for both. Other specs may override their image defaults.
func translateGemmaSelection(dep *store.Deployment) *deploy.CatalogSelection {
	const spec = "bf16-vllm-optimized-vllm-nvidia-general"
	if dep.CatalogSelectionSnapshot == "" || dep.TemplateSpecName != "" && dep.TemplateSpecName != spec {
		return nil
	}
	s, err := deploy.DecodeCatalogSelection([]byte(dep.CatalogSelectionSnapshot))
	if err != nil || s.ModelID != "google/translategemma-27b-it" || s.SpecSource != "upstream" || s.SpecName != spec {
		return nil
	}
	return &s
}

func textOnlyChatTemplate(s *deploy.CatalogSelection, args []string) bool {
	if s == nil {
		return false
	}
	if path, ok := deploy.LaunchFlag(args, "--chat-template"); ok {
		return path == "/tmp/gpuworks-translategemma-chat.jinja" && s.PreStartScript != ""
	}
	return strings.EqualFold(s.WeightRepoID, "Infomaniak-AI/vllm-translategemma-27b-it")
}
