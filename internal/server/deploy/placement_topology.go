package deploy

import (
	"fmt"

	enginenames "gpuworks.ai/gpuworks/internal/engines"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
)

// LaunchPlacementTopology reads the effective degrees from the merged
// command. A guarded profile requires inspectable engine arguments.
func LaunchPlacementTopology(engine string, launch ResolvedLaunch, nodes int) (parallelism.Spec, error) {
	out := parallelism.Spec{NNodes: nodes, TP: 1, PP: 1, DP: 1}
	if engine != EngineVLLM && engine != EngineSGLang {
		return out, fmt.Errorf("cannot verify placement topology for engine %s", engine)
	}
	if launch.CommandMode == string(CommandManual) {
		return out, fmt.Errorf("placement topology requires engine mode")
	}
	arguments := launchArguments(launch)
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
