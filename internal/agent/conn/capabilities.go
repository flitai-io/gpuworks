package conn

import (
	"strings"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

func runtimeName(h Handlers) string {
	if h == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(h.RuntimeDriverName()))
}

func validatedContainerCaps(runtimeDriver string, caps []string) []string {
	if len(caps) == 0 {
		return nil
	}
	runtimeDriver = strings.ToLower(strings.TrimSpace(runtimeDriver))
	out := make([]string, 0, len(caps))
	for _, cap := range caps {
		switch cap {
		case proto.CapWebtermContainer:
			if runtimeDriver != "udocker" {
				out = append(out, cap)
			}
		case proto.CapWebtermContainerUdocker:
			if runtimeDriver == "udocker" {
				out = append(out, cap)
			}
		}
	}
	return out
}

// validatedAppCaps keeps the app capabilities the active runtime can back:
// apps need a runtime that creates containers (not the host runtime, whose
// engines are host processes, and not none), and the sandbox endpoint speaks
// the Docker API to the node's daemon, so only docker offers it.
func validatedAppCaps(runtimeDriver string, caps []string) []string {
	runtimeDriver = strings.ToLower(strings.TrimSpace(runtimeDriver))
	if runtimeDriver == "" || runtime.TargetNamed(runtimeDriver).View == runtime.ViewNone {
		return nil
	}
	var out []string
	for _, cap := range caps {
		switch cap {
		case proto.CapApps, proto.CapAppJobs, proto.CapAppJobRanks, proto.CapAppJobLogsAnswer, proto.CapAppJobEndpoint, proto.CapAppJobModels:
			out = append(out, cap)
		case proto.CapAppsSandbox:
			if runtimeDriver == runtime.DriverDocker {
				out = append(out, cap)
			}
		case proto.CapAppWorkspaces, proto.CapAppWorkspaceSnapshots:
			// The manager offers them only for a runtime that starts a
			// stopped container again and publishes ports (commits, for
			// snapshots); docker and nerdctl do.
			if runtimeDriver == runtime.DriverDocker || runtimeDriver == runtime.DriverNerdctl {
				out = append(out, cap)
			}
		}
	}
	return out
}
