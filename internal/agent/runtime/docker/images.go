package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/commandlog"
)

// ImageExists reports whether the image is present locally.
func (d *Driver) ImageExists(ctx context.Context, image string) (bool, error) {
	slog.Debug("runtime command", "runtime", "docker", "args", commandlog.Argv([]string{"image", "inspect", image}))
	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", image).CombinedOutput()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil {
		return true, nil
	}
	if cliNoSuchImage(string(out)) {
		return false, nil
	}
	return false, fmt.Errorf("docker image inspect: %w: %s", err, strings.TrimSpace(string(out)))
}

// RemoveImage deletes a local image. Docker refuses while a container still
// uses it, and that refusal is what the operator needs to see.
func (d *Driver) RemoveImage(ctx context.Context, image string) error {
	slog.Info("runtime command", "runtime", "docker", "args", commandlog.Argv([]string{"image", "rm", image}))
	out, err := exec.CommandContext(ctx, "docker", "image", "rm", image).CombinedOutput()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("docker image rm: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// HubMirrors are the daemon's registry-mirrors.
func (d *Driver) HubMirrors(ctx context.Context) []string {
	out, err := output(ctx, 5*time.Second, "info", "--format", "{{json .RegistryConfig}}")
	if err != nil {
		return nil
	}
	var config struct{ Mirrors []string }
	if err := json.Unmarshal([]byte(out), &config); err != nil {
		return nil
	}
	return config.Mirrors
}

func (d *Driver) InspectImage(ctx context.Context, image string) (runtime.ImageInspection, error) {
	// Render the complete object instead of indexing optional Config fields in a
	// Go template. Docker omits nil fields (for example Entrypoint on alpine),
	// and the template engine treats a missing map key as an error.
	out, err := output(ctx, 10*time.Second, "image", "inspect", "--format", "{{json .}}", image)
	if err != nil {
		if ctx.Err() == nil && cliNoSuchImage(out) {
			return runtime.ImageInspection{}, fmt.Errorf("docker image inspect: %w: %s", runtime.ErrImageNotFound, strings.TrimSpace(out))
		}
		if ctx.Err() == nil && cliPermissionDenied(err, out) {
			return runtime.ImageInspection{}, fmt.Errorf("docker image inspect: %w: %s", runtime.ErrPermissionDenied, strings.TrimSpace(out))
		}
		return runtime.ImageInspection{}, fmt.Errorf("docker image inspect: %w: %s", err, strings.TrimSpace(out))
	}
	var raw struct {
		Architecture string
		ID           string `json:"Id"`
		Size         *int64 `json:"Size"`
		Config       struct {
			Labels     map[string]string
			Entrypoint []string       `json:"Entrypoint"`
			Cmd        []string       `json:"Cmd"`
			Env        []string       `json:"Env"`
			Volumes    map[string]any `json:"Volumes"`
		} `json:"Config"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &raw); err != nil {
		return runtime.ImageInspection{}, err
	}
	env := map[string]string{}
	for _, kv := range raw.Config.Env {
		if i := strings.IndexByte(kv, '='); i > 0 {
			env[kv[:i]] = kv[i+1:]
		}
	}
	vols := make([]string, 0, len(raw.Config.Volumes))
	for v := range raw.Config.Volumes {
		vols = append(vols, v)
	}
	if raw.Size != nil && *raw.Size < 0 {
		raw.Size = nil
	}
	return runtime.ImageInspection{Architecture: raw.Architecture, Labels: raw.Config.Labels, RuntimeSizeBytes: raw.Size, ID: raw.ID, Entrypoint: raw.Config.Entrypoint, Cmd: raw.Config.Cmd, Env: env, Volumes: vols}, nil
}
