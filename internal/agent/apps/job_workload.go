package apps

import (
	"strconv"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// buildJobWorkload is the container of a job run, launched from image: the
// run's command and environment, its data directories, its /dev/shm size,
// the node's network when the job asked for it and the options its compute
// network needs, no restart policy and no probe. The node's
// proxy comes first in its environment and TZ is the node's, as for an app
// instance; the run's own variables win. Its cards are granted after
// (Config.GrantDevices), through the node's device injection.
func buildJobWorkload(spec proto.AppJobRun, image string, mounts []runtime.Mount, network proto.NetworkConfig, tz string) runtime.WorkloadSpec {
	env := proxyEnv(network)
	if tz != "" {
		env["TZ"] = tz
	}
	for k, v := range spec.Env {
		env[k] = v
	}
	for _, key := range []string{"NO_PROXY", "no_proxy"} {
		env[key] = withLoopback(env[key])
	}
	// Labels only docker and nerdctl carry; the run is found again by its
	// container's name on the others.
	labels := map[string]string{
		LabelJobRun:      spec.ID,
		LabelJobInstance: spec.Instance,
		LabelJob:         spec.Job,
		LabelApp:         spec.App,
	}
	if spec.Ranks > 1 {
		labels[LabelJobRank] = strconv.Itoa(spec.Rank)
	}
	return runtime.WorkloadSpec{
		Name:        JobContainerName(spec.ID, spec.Rank, spec.Ranks),
		Image:       image,
		Env:         env,
		Mounts:      append([]runtime.Mount(nil), mounts...),
		HostNetwork: spec.HostNetwork,
		ShmBytes:    spec.ShmBytes,
		Privileged:  spec.Privileged,
		// The compute network's options (RDMA devices and limits), as the
		// server resolved them for the run's rank.
		DockerArgs: append([]string(nil), spec.DockerArgs...),
		Labels:     labels,
		Entrypoint: append([]string(nil), spec.Entrypoint...),
		Cmd:        append([]string(nil), spec.Command...),
	}
}
