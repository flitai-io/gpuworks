package deploy

import (
	"fmt"
	"strconv"
	"strings"

	enginenames "gpuworks.ai/gpuworks/internal/engines"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
)

// LaunchPlacementTopology reads the effective degrees from the merged
// command. A guarded profile requires inspectable engine arguments.
func LaunchPlacementTopology(engine string, launch ResolvedLaunch) (parallelism.Spec, error) {
	out := parallelism.Spec{NNodes: 1, TP: 1, PP: 1, DP: 1}
	if engine != EngineVLLM && engine != EngineSGLang {
		return out, fmt.Errorf("cannot verify placement topology for engine %s", engine)
	}
	if launch.CommandMode == string(CommandManual) {
		return out, fmt.Errorf("placement topology requires engine mode")
	}
	arguments := launchArguments(launch)
	if engine == EngineVLLM {
		arguments = vllmTopologyArgs(arguments)
	}
	for _, dimension := range []struct {
		flags  []string
		degree *int
	}{
		{TPFlagsForEngine(engine), &out.TP},
		{enginenames.PipelineFlags(engine), &out.PP},
		{enginenames.DataParallelFlags(engine), &out.DP},
		{[]string{"--nnodes"}, &out.NNodes},
	} {
		value, set, symbolic, err := topologyInteger(arguments, dimension.flags...)
		if err != nil {
			return out, err
		}
		if symbolic {
			return out, fmt.Errorf("placement topology requires concrete engine arguments")
		}
		if set {
			*dimension.degree = value
		}
	}
	return out.Normalized(), nil
}

// ValidateLaunchNodeCount checks the engine's node flag for older placements
// that only constrain the number of hosts. Other engines and custom entrypoints
// need not expose TP/PP/DP as CLI options.
func ValidateLaunchNodeCount(engine string, launch ResolvedLaunch, nodes int) error {
	if engine != EngineVLLM && engine != EngineSGLang {
		return nil
	}
	args := LaunchEngineArgs(engine, launch)
	if len(args) == 0 {
		return nil
	}
	n, set, symbolic, err := topologyInteger(args, "--nnodes")
	if err != nil {
		return err
	}
	if !set {
		n = 1
	}
	if symbolic || n != nodes {
		return fmt.Errorf("engine --nnodes must match the %d allocated nodes", nodes)
	}
	return nil
}

// ValidateLaunchRank checks the role the merged command will actually start.
func ValidateLaunchRank(engine string, launch ResolvedLaunch, rank int, headless bool) error {
	if engine != EngineVLLM && engine != EngineSGLang {
		return nil
	}
	args := LaunchEngineArgs(engine, launch)
	if len(args) == 0 {
		return nil
	}
	if engine == EngineVLLM {
		args = vllmTopologyArgs(args)
	}
	value := "0"
	for i, arg := range args {
		name, inline, hasValue := strings.Cut(arg, "=")
		if name != "--node-rank" {
			continue
		}
		value = inline
		if !hasValue && i+1 < len(args) {
			value = args[i+1]
		}
	}
	n, err := strconv.Atoi(value)
	if err != nil || n != rank {
		return fmt.Errorf("engine --node-rank must match assigned rank %d", rank)
	}
	if engine != EngineVLLM {
		return nil
	}
	actual, symbolic, err := topologySwitch(args, "--headless")
	if err != nil {
		return err
	}
	if symbolic || actual != headless {
		return fmt.Errorf("engine --headless must match the assigned role on rank %d", rank)
	}
	return nil
}
