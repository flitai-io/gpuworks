package nerdctl

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// What workspaces need of nerdctl (runtime/workspace.go). nerdctl keeps a
// container's writable layer in a containerd snapshot it does not name in
// inspect, so it offers no runtime.WritableLayerDirer: snapshots with
// exclude paths are refused on it.

var (
	_ runtime.ContainerStarter = (*Driver)(nil)
	_ runtime.PortPublisher    = (*Driver)(nil)
	_ runtime.Committer        = (*Driver)(nil)
	_ runtime.ContainerSizer   = (*Driver)(nil)
	_ runtime.ContainerStatser = (*Driver)(nil)
)

// commitTimeout bounds a commit: a large writable layer takes minutes.
const commitTimeout = 2 * time.Hour

// workspaceRunArgs renders the options only workspaces set: port bindings
// on the loopback (never under host network), the user and the working
// directory.
func workspaceRunArgs(spec runtime.WorkloadSpec) []string {
	var args []string
	if !spec.HostNetwork {
		for _, b := range spec.PortBindings {
			args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:%d", b.HostPort, b.Port))
		}
	}
	if spec.User != "" {
		args = append(args, "--user", spec.User)
	}
	if spec.WorkingDir != "" {
		args = append(args, "--workdir", spec.WorkingDir)
	}
	return args
}

// PublishesPorts: nerdctl renders WorkloadSpec.PortBindings.
func (d *Driver) PublishesPorts() bool { return true }

// StartContainer starts a stopped container again (nerdctl start). A
// refusal carries nerdctl's own words, marked with the cause they name
// (runtime.CLIStartError).
func (d *Driver) StartContainer(ctx context.Context, id string) error {
	out, err := d.outputMutating(ctx, 60*time.Second, "start", id)
	return runtime.CLIStartError("nerdctl", "start", err, out)
}

// Commit commits a container to ref (nerdctl commit --pause=<pause>).
func (d *Driver) Commit(ctx context.Context, id, ref string, pause bool) error {
	_, err := d.outputMutating(ctx, commitTimeout, "commit", "--pause="+strconv.FormatBool(pause), id, ref)
	return err
}

// WritableLayerSize is the container's SizeRw (nerdctl container inspect
// --size).
func (d *Driver) WritableLayerSize(ctx context.Context, id string) (int64, error) {
	out, err := d.output(ctx, 5*time.Minute, "container", "inspect", "--size", "--format", "{{.SizeRw}}", id)
	if err != nil {
		return 0, err
	}
	line := lastLine(out)
	n, err := strconv.ParseInt(line, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("unexpected nerdctl inspect size output %q", line)
	}
	return n, nil
}

// ContainerStats reads one sample of nerdctl stats.
func (d *Driver) ContainerStats(ctx context.Context, id string) (float64, int64, error) {
	out, err := d.output(ctx, 20*time.Second, "stats", "--no-stream", "--format", "{{.CPUPerc}}|{{.MemUsage}}", id)
	if err != nil {
		return 0, 0, err
	}
	return runtime.ParseStatsLine(lastLine(out))
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
