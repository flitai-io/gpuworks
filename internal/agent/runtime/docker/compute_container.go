package docker

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/commandlog"
)

// What compute containers need of docker (runtime/compute_container.go).

var (
	_ runtime.ContainerStarter  = (*Driver)(nil)
	_ runtime.Committer         = (*Driver)(nil)
	_ runtime.InitPIDer         = (*Driver)(nil)
	_ runtime.NetworkCommander  = (*Driver)(nil)
	_ runtime.ContainerSizer    = (*Driver)(nil)
	_ runtime.ContainerStatser  = (*Driver)(nil)
	_ runtime.ImageLayerCounter = (*Driver)(nil)
	_ runtime.ImagePusher       = (*Driver)(nil)
)

// commitTimeout bounds a commit: a large writable layer takes minutes.
const commitTimeout = 2 * time.Hour

// StartContainer starts a stopped container again (docker start). A refusal
// carries docker's own words.
func (d *Driver) StartContainer(ctx context.Context, id string) error {
	out, err := outputMutating(ctx, 60*time.Second, "start", id)
	if err != nil {
		return fmt.Errorf("docker start: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// Commit commits a container to ref (docker commit --pause=<pause>).
func (d *Driver) Commit(ctx context.Context, id, ref string, pause bool) error {
	image, err := containerImage(ctx, id)
	if err != nil {
		return err
	}
	config, err := output(ctx, 30*time.Second, "image", "inspect", "--format", "{{json .Config}}", image)
	if err != nil {
		return err
	}
	changes, err := runtime.ImageCommandChanges(lastLine(config))
	if err != nil {
		return err
	}
	args := append([]string{"commit", "--pause=" + strconv.FormatBool(pause)}, changes...)
	out, err := outputMutating(ctx, commitTimeout, append(args, id, ref)...)
	if err != nil {
		return fmt.Errorf("docker commit: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// PushImage pushes image (docker push). The daemon reaches the registry; the
// login rides in a private configuration of this one command.
func (d *Driver) PushImage(ctx context.Context, image string) error {
	slog.Info("runtime command", "runtime", "docker", "args", commandlog.Argv([]string{"push", image}))
	env, cleanup, err := runtime.PullAuthEnv(ctx, image, os.Environ())
	if err != nil {
		return err
	}
	defer cleanup()
	cmd := exec.CommandContext(ctx, "docker", "push", image)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker push: %w: %s", err, lastLine(string(out)))
	}
	return nil
}

// InitPID is the running container's init process as the host numbers it.
func (d *Driver) InitPID(ctx context.Context, id string) (int, error) {
	out, err := output(ctx, 10*time.Second, "inspect", "--format", "{{.State.Running}}|{{.State.Pid}}", id)
	if err != nil {
		return 0, err
	}
	running, text, _ := strings.Cut(lastLine(out), "|")
	pid, convErr := strconv.Atoi(text)
	if running != "true" || convErr != nil || pid <= 1 {
		return 0, fmt.Errorf("container %s has no running init process (%q)", id, lastLine(out))
	}
	return pid, nil
}

// NetworkCommand is the CLI that manages the runtime's networks.
func (d *Driver) NetworkCommand() []string { return []string{"docker"} }

// WritableLayerSize is the container's SizeRw (docker container inspect
// --size).
func (d *Driver) WritableLayerSize(ctx context.Context, id string) (int64, error) {
	out, err := output(ctx, 5*time.Minute, "container", "inspect", "--size", "--format", "{{.SizeRw}}", id)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(lastLine(out), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("unexpected docker inspect size output %q", lastLine(out))
	}
	return n, nil
}

// containerImage is the image the container was created from.
func containerImage(ctx context.Context, id string) (string, error) {
	out, err := output(ctx, 10*time.Second, "container", "inspect", "--format", "{{.Image}}", id)
	return lastLine(out), err
}

// ContainerImageLayers counts the layers of the container's image.
func (d *Driver) ContainerImageLayers(ctx context.Context, id string) (int, error) {
	image, err := containerImage(ctx, id)
	if err != nil {
		return 0, err
	}
	out, err := output(ctx, 30*time.Second, "image", "inspect", "--format", "{{len .RootFS.Layers}}", image)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(lastLine(out))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("unexpected docker layer count %q", lastLine(out))
	}
	return n, nil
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
