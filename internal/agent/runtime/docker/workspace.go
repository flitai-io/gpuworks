package docker

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// What workspaces need of docker (runtime/workspace.go): start a stopped
// container again, publish ports under other host ports, commit, and the
// size, directory and use of a container's writable layer.

var (
	_ runtime.ContainerStarter   = (*Driver)(nil)
	_ runtime.PortPublisher      = (*Driver)(nil)
	_ runtime.Committer          = (*Driver)(nil)
	_ runtime.ContainerSizer     = (*Driver)(nil)
	_ runtime.WritableLayerDirer = (*Driver)(nil)
	_ runtime.ContainerStatser   = (*Driver)(nil)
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

// PublishesPorts: docker renders WorkloadSpec.PortBindings.
func (d *Driver) PublishesPorts() bool { return true }

// StartContainer starts a stopped container again (docker start). A refusal
// carries docker's own words, marked with the cause they name
// (runtime.CLIStartError).
func (d *Driver) StartContainer(ctx context.Context, id string) error {
	out, err := outputMutating(ctx, 60*time.Second, "start", id)
	return runtime.CLIStartError("docker", "start", err, out)
}

// Commit commits a container to ref (docker commit --pause=<pause>).
func (d *Driver) Commit(ctx context.Context, id, ref string, pause bool) error {
	_, err := outputMutating(ctx, commitTimeout, "commit", "--pause="+strconv.FormatBool(pause), id, ref)
	return err
}

// WritableLayerSize is the container's SizeRw (docker container inspect
// --size).
func (d *Driver) WritableLayerSize(ctx context.Context, id string) (int64, error) {
	out, err := output(ctx, 5*time.Minute, "container", "inspect", "--size", "--format", "{{.SizeRw}}", id)
	if err != nil {
		return 0, err
	}
	line := lastLine(out)
	n, err := strconv.ParseInt(line, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("unexpected docker inspect size output %q", line)
	}
	return n, nil
}

// WritableLayerDir is the container's overlay2 upper directory. Another
// storage driver (or the containerd image store, which reports none) has
// no directory the agent may change.
func (d *Driver) WritableLayerDir(ctx context.Context, id string) (string, error) {
	out, err := output(ctx, 10*time.Second, "container", "inspect", "--format",
		`{{.GraphDriver.Name}}|{{if .GraphDriver.Data}}{{index .GraphDriver.Data "UpperDir"}}{{end}}`, id)
	if err != nil {
		return "", err
	}
	name, dir, ok := strings.Cut(lastLine(out), "|")
	if !ok || name != "overlay2" || !strings.HasPrefix(dir, "/") {
		return "", fmt.Errorf("container %s has no overlay2 upper directory (storage driver %q)", id, name)
	}
	return dir, nil
}

// ContainerStats reads one sample of docker stats.
func (d *Driver) ContainerStats(ctx context.Context, id string) (float64, int64, error) {
	out, err := output(ctx, 20*time.Second, "stats", "--no-stream", "--format", "{{.CPUPerc}}|{{.MemUsage}}", id)
	if err != nil {
		return 0, 0, err
	}
	return runtime.ParseStatsLine(lastLine(out))
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
