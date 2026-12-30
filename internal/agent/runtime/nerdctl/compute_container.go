package nerdctl

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/commandlog"
)

// What compute containers need of nerdctl (runtime/compute_container.go).

var (
	_ runtime.ContainerStarter  = (*Driver)(nil)
	_ runtime.Committer         = (*Driver)(nil)
	_ runtime.InitPIDer         = (*Driver)(nil)
	_ runtime.NetworkCommander  = (*Driver)(nil)
	_ runtime.CNINetworker      = (*Driver)(nil)
	_ runtime.ContainerSizer    = (*Driver)(nil)
	_ runtime.ContainerStatser  = (*Driver)(nil)
	_ runtime.ImageLayerCounter = (*Driver)(nil)
	_ runtime.ImagePusher       = (*Driver)(nil)
)

// commitTimeout bounds a commit: a large writable layer takes minutes.
const commitTimeout = 2 * time.Hour

// StartContainer starts a stopped container again (nerdctl start). A refusal
// carries nerdctl's own words.
func (d *Driver) StartContainer(ctx context.Context, id string) error {
	out, err := d.outputMutating(ctx, 60*time.Second, "start", id)
	if err != nil {
		return fmt.Errorf("nerdctl start: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// Commit commits a container to ref (nerdctl commit --pause=<pause>).
func (d *Driver) Commit(ctx context.Context, id, ref string, pause bool) error {
	image, err := d.containerImage(ctx, id)
	if err != nil {
		return err
	}
	config, err := d.output(ctx, 30*time.Second, "image", "inspect", "--format", "{{json .Config}}", image)
	if err != nil {
		return err
	}
	changes, err := runtime.ImageCommandChanges(lastLine(config))
	if err != nil {
		return err
	}
	args := append([]string{"commit", "--pause=" + strconv.FormatBool(pause)}, changes...)
	out, err := d.outputMutating(ctx, commitTimeout, append(args, id, ref)...)
	if err != nil {
		return fmt.Errorf("nerdctl commit: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// PushImage pushes image (nerdctl push), through the proxy of the context. The
// login rides in a private configuration of this one command.
func (d *Driver) PushImage(ctx context.Context, image string) error {
	slog.Info("runtime command", "runtime", "nerdctl", "args", commandlog.Argv([]string{"-n", d.ns, "push", image}))
	env, cleanup, err := runtime.PullAuthEnvIn(ctx, image, runtime.PullProxyEnv(ctx, os.Environ()), d.authDir)
	if err != nil {
		return err
	}
	defer cleanup()
	cmd := exec.CommandContext(ctx, "nerdctl", "-n", d.ns, "push", image)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nerdctl push: %w: %s", err, lastLine(string(out)))
	}
	return nil
}

// InitPID is the running container's init process as the host numbers it.
func (d *Driver) InitPID(ctx context.Context, id string) (int, error) {
	out, err := d.output(ctx, 10*time.Second, "inspect", "--format", "{{.State.Running}}|{{.State.Pid}}", id)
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

// CNIConfigFile is the network's configuration as nerdctl lists it. Only
// nerdctl knows where that is: 1.x keeps every network in the CNI directory,
// 2.x those of a namespace in a directory of their own. The list has no format
// with the file in it, so this reads the table, whose id column can be empty.
func (d *Driver) CNIConfigFile(ctx context.Context, network string) (string, error) {
	out, err := d.output(ctx, 10*time.Second, "network", "ls")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) >= 2 && f[len(f)-2] == network && filepath.IsAbs(f[len(f)-1]) {
			return f[len(f)-1], nil
		}
	}
	return "", fmt.Errorf("nerdctl lists no configuration file for network %s", network)
}

// NetworkCommand is the CLI that manages the runtime's networks.
func (d *Driver) NetworkCommand() []string { return []string{"nerdctl", "-n", d.ns} }

// WritableLayerSize is the container's SizeRw (nerdctl container inspect
// --size).
func (d *Driver) WritableLayerSize(ctx context.Context, id string) (int64, error) {
	out, err := d.output(ctx, 5*time.Minute, "container", "inspect", "--size", "--format", "{{.SizeRw}}", id)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(lastLine(out), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("unexpected nerdctl inspect size output %q", lastLine(out))
	}
	return n, nil
}

// containerImage is the image the container was created from.
func (d *Driver) containerImage(ctx context.Context, id string) (string, error) {
	out, err := d.output(ctx, 10*time.Second, "container", "inspect", "--format", "{{.Image}}", id)
	return lastLine(out), err
}

// ContainerImageLayers counts the layers of the container's image.
func (d *Driver) ContainerImageLayers(ctx context.Context, id string) (int, error) {
	image, err := d.containerImage(ctx, id)
	if err != nil {
		return 0, err
	}
	out, err := d.output(ctx, 30*time.Second, "image", "inspect", "--format", "{{len .RootFS.Layers}}", image)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(lastLine(out))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("unexpected nerdctl layer count %q", lastLine(out))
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

var _ runtime.ImageSizer = (*Driver)(nil)

// ImageSize is a local image's size, all layers, as nerdctl's docker
// compatible inspect reports it (the native one InspectImage reads has none).
func (d *Driver) ImageSize(ctx context.Context, ref string) (int64, error) {
	out, err := d.commandOutput(ctx, time.Minute, []string{"image", "inspect", "--format", "{{.Size}}", ref}, (*exec.Cmd).Output)
	if err != nil {
		return 0, err
	}
	size, err := strconv.ParseInt(lastLine(out), 10, 64)
	if err != nil || size <= 0 {
		return 0, fmt.Errorf("unexpected nerdctl image size %q", lastLine(out))
	}
	return size, nil
}
