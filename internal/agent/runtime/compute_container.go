package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Compute containers (proto.ComputeContainer, ADR 0173) need more of a runtime than
// the other workloads: a stopped container started again (its writable layer
// is the user's files), a container committed to an image, the pid of its
// init process (ports are reached from inside its network namespace), and the
// size and directory of its writable layer. Each is an optional interface.

// Network names a container network the node holds.
type Network string

// ContainerArgs are the docker run options of the workload's network,
// hostname, user and working directory, which nerdctl takes too.
func (s WorkloadSpec) ContainerArgs() []string {
	var args []string
	if s.Network != "" && !s.HostNetwork {
		args = append(args, "--network", string(s.Network))
	}
	if s.Hostname != "" {
		args = append(args, "--hostname", s.Hostname)
	}
	return args
}

// ContainerStarter starts an existing, stopped container again, keeping
// its writable layer, devices and environment (docker start).
type ContainerStarter interface {
	StartContainer(ctx context.Context, id string) error
}

// Committer commits a container (running or stopped) to image ref, pausing
// a running one while it does when pause is set. The new image starts what the
// container's image starts (ImageCommandChanges), not what the container was
// started with, which is the platform's init.
type Committer interface {
	Commit(ctx context.Context, id, ref string, pause bool) error
}

// ImageCommandChanges are the options of a commit that give the new image the
// entrypoint and command of config, the JSON of an image's configuration as
// docker and nerdctl print it. The container of an image without an entrypoint
// must have none: docker keeps the container's where a change asks for none. It
// does so for the command too, so an image that runs nothing gets a shell.
func ImageCommandChanges(config string) ([]string, error) {
	var image struct{ Entrypoint, Cmd []string }
	if err := json.Unmarshal([]byte(config), &image); err != nil {
		return nil, fmt.Errorf("read the image's configuration: %w", err)
	}
	command := append([]string{}, image.Cmd...) // [], never null
	var out []string
	if len(image.Entrypoint) > 0 {
		entrypoint, err := json.Marshal(image.Entrypoint)
		if err != nil {
			return nil, err
		}
		out = append(out, "--change", "ENTRYPOINT "+string(entrypoint))
	} else if len(command) == 0 {
		command = []string{"/bin/sh"}
	}
	cmd, err := json.Marshal(command)
	if err != nil {
		return nil, err
	}
	return append(out, "--change", "CMD "+string(cmd)), nil
}

// InitPIDer names the init process of a running container as the host numbers
// it. A container that is not running is an error.
type InitPIDer interface {
	InitPID(ctx context.Context, id string) (int, error)
}

// CNINetworker is a NetworkCommander whose networks are CNI configurations its
// CLI cannot set up fully. CNIConfigFile is the file that configures a network
// that exists.
type CNINetworker interface {
	CNIConfigFile(ctx context.Context, network string) (string, error)
}

// NetworkCommander is the command, with the options that select the runtime's
// own namespace, that manages its container networks ("<cli> network ...").
type NetworkCommander interface {
	NetworkCommand() []string
}

// ContainerSizer reports the size of a container's writable layer in bytes.
type ContainerSizer interface {
	WritableLayerSize(ctx context.Context, id string) (int64, error)
}

// ContainerStatser reports a running container's CPU use (percent of one
// core summed over cores, as the runtime prints it) and memory use.
type ContainerStatser interface {
	ContainerStats(ctx context.Context, id string) (cpuPercent float64, memBytes int64, err error)
}

// ImageLayerCounter counts the layers of the image a container was created
// from.
type ImageLayerCounter interface {
	ContainerImageLayers(ctx context.Context, id string) (int, error)
}

// Flattener writes a stopped container to a single-layer image that keeps its
// filesystem, environment, entrypoint, command, user and working directory.
// No driver implements it yet.
type Flattener interface {
	Flatten(ctx context.Context, id, ref string) error
}

// RunsComputeContainers reports whether driver can run compute containers: start a
// stopped one again, commit one and name its init process.
func RunsComputeContainers(driver Driver) bool {
	if driver == nil {
		return false
	}
	_, starts := driver.(ContainerStarter)
	_, commits := driver.(Committer)
	_, pids := driver.(InitPIDer)
	_, networks := driver.(NetworkCommander)
	return starts && commits && pids && networks
}

// ParseStatsLine reads one line of `stats --no-stream --format
// '{{.CPUPerc}}|{{.MemUsage}}'` as docker and nerdctl print it, e.g.
// "12.50%|1.5GiB / 31.2GiB": the CPU percent and the used memory in bytes.
func ParseStatsLine(line string) (float64, int64, error) {
	cpu, mem, ok := strings.Cut(strings.TrimSpace(line), "|")
	if !ok {
		return 0, 0, fmt.Errorf("unexpected stats output %q", line)
	}
	pct, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(cpu), "%"), 64)
	if err != nil {
		return 0, 0, fmt.Errorf("unexpected stats CPU %q", cpu)
	}
	used, _, _ := strings.Cut(mem, "/")
	bytes, err := parseStatsBytes(strings.TrimSpace(used))
	if err != nil {
		return 0, 0, err
	}
	return pct, bytes, nil
}

// statsUnits are the unit suffixes stats prints, longest first so "MiB"
// is tried before "B".
var statsUnits = []struct {
	suffix string
	scale  float64
}{
	{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40},
	{"kB", 1e3}, {"KB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12}, {"B", 1},
}

func parseStatsBytes(s string) (int64, error) {
	for _, u := range statsUnits {
		if num, ok := strings.CutSuffix(s, u.suffix); ok {
			v, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
			if err != nil || v < 0 {
				break
			}
			return int64(v * u.scale), nil
		}
	}
	return 0, fmt.Errorf("unexpected stats memory %q", s)
}

// ImageSizer reports a local image's size, for a driver whose InspectImage
// does not.
type ImageSizer interface {
	ImageSize(ctx context.Context, ref string) (int64, error)
}
