package recording

import (
	"context"
	"fmt"
	"os"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// What a compute container needs of a runtime (runtime.RunsComputeContainers).
var (
	_ runtime.ContainerStarter = (*Driver)(nil)
	_ runtime.Committer        = (*Driver)(nil)
	_ runtime.InitPIDer        = (*Driver)(nil)
	_ runtime.NetworkCommander = (*Driver)(nil)
)

// StartContainer starts a stopped container again; like the runtimes, it
// leaves a running one alone and refuses one that does not exist.
func (d *Driver) StartContainer(_ context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	id = containerID(id)
	if _, exists := d.running[id]; !exists {
		return fmt.Errorf("no such container: %s", id)
	}
	d.running[id] = true
	return nil
}

// Commit makes ref an image the driver has.
func (d *Driver) Commit(_ context.Context, id, ref string, _ bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.running[containerID(id)]; !exists {
		return fmt.Errorf("no such container: %s", id)
	}
	delete(d.missingImages, ref)
	return nil
}

// PushImage pushes nowhere; like the runtimes, it refuses an image that is not
// there.
func (d *Driver) PushImage(_ context.Context, image string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.missingImages[image] {
		return fmt.Errorf("no such image: %s", image)
	}
	return nil
}

// InitPID is this process's: a recorded container has none of its own.
func (d *Driver) InitPID(_ context.Context, id string) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.running[containerID(id)] {
		return 0, fmt.Errorf("container %s is not running", id)
	}
	return os.Getpid(), nil
}

// NetworkCommand names no program of the host: whoever drives a recorded
// container's network supplies the runner (agent Config.ComputeContainerHost).
func (d *Driver) NetworkCommand() []string { return []string{"recording-network"} }
