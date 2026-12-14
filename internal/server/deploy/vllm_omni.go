package deploy

import (
	"slices"
	"strings"

	enginenames "gpuworks.ai/gpuworks/internal/engines"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// vllm-omni takes over `vllm serve` only when the command line carries --omni
// (vllm_omni/entrypoints/cli/main.py); without it the same image runs plain
// vLLM. The adapter reads that switch, never the image name: an omni image
// serves ordinary models too.
func isVLLMOmniLaunch(arguments []string) bool {
	for _, argument := range arguments {
		if argument == "--omni" {
			return true
		}
	}
	return false
}

// Omni 0.34 rejects a global TP flag when more than one stage could consume
// it. On one GPU the automatic TP of one is redundant, so let the stage
// config supply it. Explicit flags in the launch args keep their precedence.
func vllmOmniUsesStageTP(image string, p Params) bool {
	if p.AssignedGPUs != 1 || p.TensorParallel > 1 || p.PipelineParallel > 1 || p.DataParallel > 1 || p.multiRank() {
		return false
	}
	if !isVLLMOmniLaunch(p.TemplateArgs) && !isVLLMOmniLaunch(p.ExtraArgs) {
		return false
	}
	return vllmOmniHasStageFlags(image, p.ImageCapabilities.EngineVersion)
}

func vllmOmniHasStageFlags(image, catalogVersion string) bool {
	version := ImageEngineVersion("vllm-omni", image, catalogVersion)
	return version != "" && compareVersion(version, "0.34.0") >= 0
}

// validateOmniSleep checks the effective command, including a recognized manual invocation.
// Template wrappers such as MOSS forward the engine-mode argv to vllm serve.
func validateOmniSleep(input ResolveLaunchInput, launch ResolvedLaunch) error {
	if input.Engine.Name() != EngineVLLM || !vllmOmniHasStageFlags(input.Image, input.Params.ImageCapabilities.EngineVersion) {
		return nil
	}
	args := LaunchEngineArgs(EngineVLLM, launch)
	if !isVLLMOmniLaunch(args) {
		return nil
	}
	features, _ := enginenames.ArgumentFeatures(EngineVLLM, args)
	if input.Params.Sleepable || slices.Contains(features, enginenames.EngineSleep) {
		return messages.NewProductError(messages.ErrorVLLMOmniGlobalSleep, "disable sleepable and remove the top-level --enable-sleep-mode for vLLM-Omni 0.34 and later", nil)
	}
	return nil
}

// ImageWarnings reads the final server invocation; a model name, a shell
// comment or an argument passed to another executable cannot request Omni.
func (e vLLMEngine) ImageWarnings(launch ResolvedLaunch, image string, lookup ImageOmniLookup) []messages.Warning {
	args := launchArguments(launch)
	if script, ok := manualScriptEngineCommand(e.Name(), launch); ok {
		args = script
	}
	if !isEngineServerCommand(e.Name(), args) || !isVLLMOmniLaunch(args) {
		return nil
	}
	image = strings.TrimSpace(image)
	if image == "" {
		return nil
	}
	params := map[string]any{"image": image}
	var support *bool
	if lookup != nil {
		support = lookup(image)
	}
	if support == nil {
		return []messages.Warning{{Code: messages.WarningVLLMOmniUnverified, Params: params, Severity: messages.SeverityWarning}}
	}
	if *support {
		return nil
	}
	return []messages.Warning{{Code: messages.WarningVLLMOmniMissing, Params: params, Severity: messages.SeverityError}}
}

// DefaultApplicable leaves the GPU memory share of an omni launch to
// vllm-omni. A vllm-omni pipeline sizes each stage from its deploy config
// (Fish Speech: 0.6 for the talker, 0.1 for the codec), and a command-line
// --gpu-memory-utilization replaces every stage's share with the one figure,
// so the first stage takes the card and the next starts on whatever is left.
// Admission still charges the dictionary default for the unstated share
// (planning reads DefaultGPUMemUtil), as it does for any other launch that
// states none. The per-request metrics switch gets its default only where the
// release takes its flag (vllmAcceptsRequestMetrics).
func (vLLMEngine) DefaultApplicable(key string, launch LaunchShape) bool {
	arguments := append(append([]string(nil), launch.Entrypoint...), launch.Args...)
	switch key {
	case "max_model_len":
		return vllmAcceptsContextAuto(launch.EngineVersion) && !isVLLMOmniLaunch(arguments)
	case "gpu_memory_utilization":
		return !isVLLMOmniLaunch(arguments)
	case "enable_request_metrics":
		return vllmAcceptsRequestMetrics(launch.EngineVersion, arguments)
	}
	return true
}

// omniParallelFlags are the vllm-omni diffusion degrees that take GPUs of
// their own beside tensor and pipeline parallelism: the world is
// tp × pp × ulysses × ring × cfg (DiffusionParallelConfig). HSDP and VAE patch
// parallelism shard work across those same ranks and take none.
var omniParallelFlags = [][]string{
	{"--usp", "--ulysses-degree"},
	{"--ring", "--ring-degree"},
	{"--cfg-parallel-size"},
}

// omniParallelDegree multiplies the diffusion degrees an omni launch states.
// symbolic reports a degree still waiting for a placement variable, which
// leaves the world for the expanded launch to judge.
func omniParallelDegree(arguments []string) (degree int, symbolic bool, err error) {
	degree = 1
	if !isVLLMOmniLaunch(arguments) {
		return degree, false, nil
	}
	for _, names := range omniParallelFlags {
		value, set, valueSymbolic, err := topologyInteger(arguments, names...)
		if err != nil {
			return 0, false, err
		}
		if valueSymbolic {
			return 0, true, nil
		}
		if set {
			degree *= value
		}
	}
	return degree, false, nil
}
