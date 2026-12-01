package runtime

import "context"

// Signaler is optional: a driver that can send one signal to a container's
// main process without stopping it on its own schedule. A job run's cancel
// sends SIGTERM through it, waits the run's grace and then sends SIGKILL; a
// driver without it is stopped with Stop (its own graceful stop, then a
// kill). Signal names a signal as the runtime's CLI does ("TERM", "KILL").
// A container that is gone or no longer running is no error.
type Signaler interface {
	Signal(ctx context.Context, containerID, signal string) error
}
