package deployment

import (
	"crypto/sha256"
	"encoding/hex"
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
	// Read the few snapshot fields needed by older launches once per deployment.
	var selection struct {
		PreStartScript string `json:"pre_start_script"`
		WeightRepoID   string `json:"weight_repo_id"`
	}
	if dep.CatalogSelectionSnapshot != "" {
		_ = json.Unmarshal([]byte(dep.CatalogSelectionSnapshot), &selection)
	}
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
		languageOnly, imageDisabled := deploy.VLLMInputRestrictions(args)
		if languageOnly || textOnlyChatTemplate(args, desired.ResolvedLaunch.PreStartScript, selection.PreStartScript, selection.WeightRepoID) {
			if modalities == nil {
				return []string{"text"}
			}
			return slices.DeleteFunc(modalities, func(value string) bool { return value != "text" })
		}
		if imageDisabled {
			if modalities == nil {
				modalities = []string{"text", "audio", "video"}
			} else {
				modalities = slices.DeleteFunc(modalities, func(value string) bool { return value == "image" })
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

// Earlier catalogs wrote both the vision and text-only adapters to the same
// path. Only the exact shipped text-only script identifies that legacy file.
func textOnlyChatTemplate(args []string, launchScript, savedScript, weightRepo string) bool {
	path, custom := deploy.LaunchFlag(args, "--chat-template")
	if !custom {
		return strings.EqualFold(weightRepo, "Infomaniak-AI/vllm-translategemma-27b-it")
	}
	switch path {
	case "/tmp/gpuworks-translategemma-text-only.jinja":
		return true
	case "/tmp/gpuworks-translategemma-chat.jinja":
		if launchScript == "" {
			launchScript = savedScript
		}
		digest := sha256.Sum256([]byte(strings.TrimSpace(launchScript)))
		return hex.EncodeToString(digest[:]) == "d4602f8212abec2fa3740ff5c33385826642ed02a743c5237cd931c6185225d1"
	default:
		return false
	}
}
