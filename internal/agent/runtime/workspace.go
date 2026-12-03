package runtime

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Workspaces (proto.AppWorkspace) need more of a runtime than the other
// workloads: a stopped container started again (its writable layer is the
// user's files), container ports published under host ports of the
// platform's choosing, a container committed to an image, and the size and
// directory of its writable layer. Each is an optional interface: a driver
// that lacks one cannot run workspaces (or snapshots, or excludes), and the
// agent says so with a code instead of approximating it.

// PortBinding publishes container port Port on the node's loopback at
// HostPort (127.0.0.1:HostPort -> Port). Only a PortPublisher renders it.
type PortBinding struct {
	HostPort int
	Port     int
}

// ContainerStarter starts an existing, stopped container again, keeping
// its writable layer, devices and environment (docker start).
type ContainerStarter interface {
	StartContainer(ctx context.Context, id string) error
}

// PortPublisher reports that the driver renders WorkloadSpec.PortBindings.
type PortPublisher interface {
	PublishesPorts() bool
}

// Committer commits a container (running or stopped) to image ref, pausing
// a running one while it does when pause is set.
type Committer interface {
	Commit(ctx context.Context, id, ref string, pause bool) error
}

// ContainerSizer reports the size of a container's writable layer in bytes.
type ContainerSizer interface {
	WritableLayerSize(ctx context.Context, id string) (int64, error)
}

// WritableLayerDirer reports the host directory holding a stopped
// container's writable layer (overlay2's upper directory). Changing it is
// only safe while the container does not run.
type WritableLayerDirer interface {
	WritableLayerDir(ctx context.Context, id string) (string, error)
}

// ContainerStatser reports a running container's CPU use (percent of one
// core summed over cores, as the runtime prints it) and memory use.
type ContainerStatser interface {
	ContainerStats(ctx context.Context, id string) (cpuPercent float64, memBytes int64, err error)
}

// RunsWorkspaces reports whether driver can run workspaces: start a stopped
// container again and publish ports.
func RunsWorkspaces(driver Driver) bool {
	if driver == nil {
		return false
	}
	_, starts := driver.(ContainerStarter)
	pub, ok := driver.(PortPublisher)
	return starts && ok && pub.PublishesPorts()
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

// CommitsContainers reports whether driver can commit a container.
func CommitsContainers(driver Driver) bool {
	_, ok := driver.(Committer)
	return ok
}
