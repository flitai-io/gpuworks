package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

var (
	_ runtime.Flattener         = (*Driver)(nil)
	_ runtime.ImageUserResolver = (*Driver)(nil)
)

// ImageUserID is the numeric user of a local image (runtime.ImageUserID).
func (d *Driver) ImageUserID(ctx context.Context, image string) (int, error) {
	return runtime.ImageUserID(ctx, func(ctx context.Context, args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "docker", args...).Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = fmt.Errorf("%w: %s", err, lastLine(string(exit.Stderr)))
		}
		return string(out), err
	}, image)
}

// imageConfig is what of an image's configuration a flattened image keeps.
type imageConfig struct {
	User         string
	Env          []string
	Entrypoint   []string
	Cmd          []string
	WorkingDir   string
	Labels       map[string]string
	ExposedPorts map[string]struct{}
	Volumes      map[string]struct{}
	StopSignal   string
	Healthcheck  *struct {
		Test          []string
		Interval      time.Duration
		Timeout       time.Duration
		StartPeriod   time.Duration
		StartInterval time.Duration
		Retries       int
	}
}

// Flatten saves the container's filesystem as a single-layer image ref with
// the configuration of the image the container runs: docker export carries
// files only, so every setting is restated to docker import.
func (d *Driver) Flatten(ctx context.Context, id, ref string) error {
	image, err := exec.CommandContext(ctx, "docker", "container", "inspect", "--format", "{{.Image}}", id).Output()
	if err != nil {
		return fmt.Errorf("docker container inspect %s: %w", id, err)
	}
	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{json .Config}}", strings.TrimSpace(string(image))).Output()
	if err != nil {
		return fmt.Errorf("docker image inspect: %w", err)
	}
	var cfg imageConfig
	if err := json.Unmarshal(out, &cfg); err != nil {
		return fmt.Errorf("read the image configuration: %w", err)
	}
	changes, err := importChanges(cfg)
	if err != nil {
		return err
	}
	args := []string{"import"}
	for _, change := range changes {
		args = append(args, "--change", change)
	}
	return exportImport(ctx, id, append(args, "-", ref))
}

// exportImport pipes docker export into docker import. An import of a cut-off
// export succeeds, so a failed export removes what was imported.
func exportImport(ctx context.Context, id string, importArgs []string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = read.Close() }()
	export := exec.CommandContext(ctx, "docker", "export", id)
	var exportErr, importOut strings.Builder
	export.Stdout, export.Stderr = write, &exportErr
	imp := exec.CommandContext(ctx, "docker", importArgs...)
	imp.Stdin, imp.Stdout, imp.Stderr = read, io.Discard, &importOut
	if err := imp.Start(); err != nil {
		_ = write.Close()
		return fmt.Errorf("docker import: %w", err)
	}
	// Only the importer reads: its early exit then ends the export.
	_ = read.Close()
	err = export.Run()
	if err != nil {
		cancel() // before the importer takes a cut stream for a whole one
	}
	_ = write.Close()
	impErr := imp.Wait()
	ref := importArgs[len(importArgs)-1]
	if err != nil {
		_ = exec.Command("docker", "image", "rm", ref).Run()
		return fmt.Errorf("docker export %s: %w: %s %s", id, err, lastLine(exportErr.String()), lastLine(importOut.String()))
	}
	if impErr != nil {
		return fmt.Errorf("docker import: %w: %s", impErr, lastLine(importOut.String()))
	}
	return nil
}

// quote writes s as a double-quoted Dockerfile word that expands nothing.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`).Replace(s) + `"`
}

// importChanges states cfg as Dockerfile instructions. A value a single
// instruction line cannot hold is refused rather than altered.
func importChanges(cfg imageConfig) ([]string, error) {
	var out []string
	var bad error
	line := func(instruction string) {
		if strings.ContainsAny(instruction, "\r\n") {
			bad = errors.New("the image's configuration has a value with a line break, which a flattened image cannot keep")
		}
		out = append(out, instruction)
	}
	list := func(name string, values []string) {
		b, _ := json.Marshal(values)
		line(name + " " + string(b))
	}
	for _, entry := range cfg.Env {
		key, value, _ := strings.Cut(entry, "=")
		line("ENV " + key + "=" + quote(value))
	}
	for _, key := range sortedKeys(cfg.Labels) {
		line("LABEL " + quote(key) + "=" + quote(cfg.Labels[key]))
	}
	for _, port := range sortedKeys(cfg.ExposedPorts) {
		line("EXPOSE " + port)
	}
	if len(cfg.Volumes) > 0 {
		list("VOLUME", sortedKeys(cfg.Volumes))
	}
	if cfg.WorkingDir != "" {
		line("WORKDIR " + strings.ReplaceAll(cfg.WorkingDir, `$`, `\$`))
	}
	if cfg.User != "" {
		line("USER " + cfg.User)
	}
	if cfg.StopSignal != "" {
		line("STOPSIGNAL " + cfg.StopSignal)
	}
	if len(cfg.Entrypoint) > 0 {
		list("ENTRYPOINT", cfg.Entrypoint)
	}
	if len(cfg.Cmd) > 0 {
		list("CMD", cfg.Cmd)
	}
	if h := cfg.Healthcheck; h != nil && len(h.Test) > 0 {
		var flags string
		for _, f := range []struct {
			name  string
			value time.Duration
		}{{"interval", h.Interval}, {"timeout", h.Timeout}, {"start-period", h.StartPeriod}, {"start-interval", h.StartInterval}} {
			if f.value > 0 {
				flags += " --" + f.name + "=" + f.value.String()
			}
		}
		if h.Retries > 0 {
			flags += fmt.Sprintf(" --retries=%d", h.Retries)
		}
		switch h.Test[0] {
		case "NONE":
			line("HEALTHCHECK NONE")
		case "CMD":
			b, _ := json.Marshal(h.Test[1:])
			line("HEALTHCHECK" + flags + " CMD " + string(b))
		case "CMD-SHELL":
			line("HEALTHCHECK" + flags + " CMD " + strings.Join(h.Test[1:], " "))
		default:
			return nil, fmt.Errorf("unknown healthcheck form %q", h.Test[0])
		}
	}
	return out, bad
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
