package runkit

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Device is one accelerator visible to the job, as a backend found it.
// Index is the ordinal the tool sees (0-based, in the backend's order);
// Name and UUID are empty when the backend cannot tell.
type Device struct {
	Index int    `json:"index"`
	Name  string `json:"name,omitempty"`
	UUID  string `json:"uuid,omitempty"`
}

// Backend is the part of an app's accelerator backend that says whether
// its accelerator is in the container.
type Backend interface {
	// Name is the backend's name in the run record ("nvidia").
	Name() string
	// Devices lists the visible devices. An empty list means the backend's
	// accelerator is not there; an error says why it could not tell.
	Devices(ctx context.Context) ([]Device, error)
}

// ErrNoAccelerator is a run's failure when no backend sees a device.
var ErrNoAccelerator = errors.New("no supported accelerator is visible in the container")

// SelectBackend returns the first backend that sees devices. When none
// does, the error wraps ErrNoAccelerator and names what each backend
// found, so the log says why.
func SelectBackend[B Backend](ctx context.Context, backends []B) (B, []Device, error) {
	var notes []string
	for _, b := range backends {
		devs, err := b.Devices(ctx)
		switch {
		case err != nil:
			notes = append(notes, fmt.Sprintf("%s: %v", b.Name(), err))
		case len(devs) == 0:
			notes = append(notes, b.Name()+": no device visible")
		default:
			return b, devs, nil
		}
	}
	var zero B
	if len(notes) == 0 {
		notes = append(notes, "no backend")
	}
	return zero, nil, fmt.Errorf("%w (%s)", ErrNoAccelerator, strings.Join(notes, "; "))
}
