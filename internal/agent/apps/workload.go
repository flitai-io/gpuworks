package apps

import (
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// loopback is what NO_PROXY always holds for an app: its gateway endpoint
// and its own web port are on the node's loopback.
var loopback = []string{"127.0.0.1", "localhost", "::1"}

// SandboxDockerHost is DOCKER_HOST inside an app with a sandbox endpoint.
const SandboxDockerHost = "unix://" + proto.SandboxSocketDir + "/docker.sock"

// buildWorkload is the container of spec, launched from image. It runs in the
// host network (its web port and gateway endpoint are on the node's
// loopback), with no accelerator and no restart policy (the worker restarts
// it). The node's proxy comes first in its environment, so the server's own
// variables win; NO_PROXY keeps the loopback whatever they say. TZ is the
// node's time zone (tz) unless the server's variables set it, so the app's
// clock reads as the node's rather than UTC.
func buildWorkload(spec proto.AppDesiredState, image string, mounts []runtime.Mount, network proto.NetworkConfig, sandboxDir, tz string) runtime.WorkloadSpec {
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
	mounts = append([]runtime.Mount(nil), mounts...)
	if sandboxDir != "" {
		env["DOCKER_HOST"] = SandboxDockerHost
		mounts = append(mounts, runtime.Mount{Source: sandboxDir, Target: proto.SandboxSocketDir})
	}
	ws := runtime.WorkloadSpec{
		Name:        ContainerName(spec.ID),
		Image:       image,
		Env:         env,
		Mounts:      mounts,
		HostNetwork: true,
		ShmBytes:    spec.ShmBytes,
		Privileged:  spec.Privileged,
		// Labels only docker and nerdctl carry; other runtimes ignore them
		// and the generation is read from the agent's marker instead.
		Labels: map[string]string{
			LabelInstance:   spec.ID,
			LabelGeneration: strconv.FormatInt(spec.Generation, 10),
			LabelApp:        spec.App,
		},
	}
	if spec.WebPort > 0 {
		// Published only where host networking is not available (Docker
		// Desktop); ignored under the host network.
		ws.Ports = []int{spec.WebPort}
	}
	// Compose semantics (proto.AppDesiredState): the entrypoint replaces the
	// image's, the command its CMD.
	ws.Entrypoint = append([]string(nil), spec.Entrypoint...)
	ws.Cmd = append([]string(nil), spec.Command...)
	return ws
}

// proxyEnv is the node's proxy for an app, in both spellings tools read.
func proxyEnv(network proto.NetworkConfig) map[string]string {
	env := map[string]string{}
	set := func(key, value string) {
		if value = strings.TrimSpace(value); value != "" {
			env[strings.ToUpper(key)] = value
			env[strings.ToLower(key)] = value
		}
	}
	set("HTTP_PROXY", network.HTTPProxy)
	set("HTTPS_PROXY", network.HTTPSProxy)
	set("NO_PROXY", network.NoProxy)
	return env
}

// withLoopback is a NO_PROXY list that holds the loopback names.
func withLoopback(list string) string {
	var out []string
	seen := map[string]bool{}
	for _, entry := range append(strings.Split(list, ","), loopback...) {
		entry = strings.TrimSpace(entry)
		if entry == "" || seen[strings.ToLower(entry)] {
			continue
		}
		seen[strings.ToLower(entry)] = true
		out = append(out, entry)
	}
	return strings.Join(out, ",")
}
