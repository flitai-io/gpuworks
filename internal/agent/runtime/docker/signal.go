package docker

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

var _ runtime.Signaler = (*Driver)(nil)

// Signal sends signal to the container's main process (docker kill
// --signal). A container that is gone or no longer running is no error.
func (d *Driver) Signal(ctx context.Context, id, signal string) error {
	out, err := outputMutating(ctx, 30*time.Second, "kill", "--signal", signal, id)
	if err != nil && (cliAnsweredNoSuchContainer(err, out) || cliAnsweredNotRunning(err, out)) {
		return nil
	}
	return err
}

// cliAnsweredNotRunning reports whether a failed docker kill was the CLI
// answering that the container has already stopped ("container abc is not
// running", "Container abc is not running").
func cliAnsweredNotRunning(err error, out string) bool {
	var exitErr *exec.ExitError
	if err == nil || !errors.As(err, &exitErr) {
		return false
	}
	return strings.Contains(strings.ToLower(out), "is not running")
}
