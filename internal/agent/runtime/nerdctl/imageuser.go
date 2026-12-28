package nerdctl

import (
	"context"
	"os/exec"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

var _ runtime.ImageUserResolver = (*Driver)(nil)

// ImageUserID is the numeric user of a local image (runtime.ImageUserID).
func (d *Driver) ImageUserID(ctx context.Context, image string) (int, error) {
	return runtime.ImageUserID(ctx, func(ctx context.Context, args ...string) (string, error) {
		return d.commandOutput(ctx, time.Minute, args, (*exec.Cmd).Output)
	}, image)
}
