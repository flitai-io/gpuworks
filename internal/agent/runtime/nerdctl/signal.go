package nerdctl

import (
	"context"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

var _ runtime.Signaler = (*Driver)(nil)

// Signal sends signal to the container's main process (nerdctl kill
// --signal). A container that is gone or no longer running is no error.
func (d *Driver) Signal(ctx context.Context, id, signal string) error {
	out, err := d.outputMutating(ctx, 30*time.Second, "kill", "--signal", signal, id)
	if cliAnswered(err) && (cliNoSuchContainer(out) || cliNotRunning(out)) {
		return nil
	}
	return err
}

// cliNotRunning reports whether nerdctl output says the container has
// already stopped ("cannot kill container ...: is not running").
func cliNotRunning(out string) bool {
	return strings.Contains(strings.ToLower(out), "is not running")
}
