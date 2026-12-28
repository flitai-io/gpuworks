package computecontainers

import (
	"context"
	"errors"
	"slices"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// An image may declare paths as volumes (VOLUME). The runtime then gives every
// container a volume of its own there, which a commit does not save and which
// outlives the container: the agent hands it on at a rebind and removes it
// with the compute container.

type imageVolume struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// imageVolumes are the volumes of the container. The compute container's own mounts
// are directories, so every volume is one its image declared.
func imageVolumes(ctx context.Context, driver runtime.Driver, name string) ([]imageVolume, error) {
	inspector, ok := driver.(runtime.WorkloadInspector)
	if !ok {
		return nil, errors.New("this node's runtime cannot tell a container's volumes")
	}
	in, err := inspector.InspectWorkload(ctx, name)
	if err != nil {
		return nil, err
	}
	var out []imageVolume
	for _, mount := range in.Mounts {
		if mount.Type != "volume" {
			continue
		}
		if mount.Name == "" {
			return nil, errors.New("the volume at " + mount.Destination + " has no name")
		}
		out = append(out, imageVolume{Name: mount.Name, Target: mount.Destination})
	}
	if len(out) > 0 && !runtime.SupportsNamedVolumes(driver) {
		return nil, errors.New("this node's runtime cannot hand a volume to another container")
	}
	return out, nil
}

// withVolumes are mounts and the volumes, but for a path something else is
// mounted at.
func withVolumes(mounts []runtime.Mount, volumes []imageVolume) []runtime.Mount {
	for _, v := range volumes {
		if !slices.ContainsFunc(mounts, func(m runtime.Mount) bool { return m.Target == v.Target }) {
			mounts = append(mounts, runtime.Mount{Volume: v.Name, Target: v.Target})
		}
	}
	return mounts
}

// dropVolumes removes the volumes the marker names, which no container has any
// more. One the runtime will not remove is logged and forgotten.
func (m *Manager) dropVolumes(ctx context.Context, driver runtime.Driver, mk *marker) {
	remover, ok := driver.(runtime.VolumeRemover)
	for _, v := range mk.Volumes {
		err := errors.New("this node's runtime cannot remove volumes")
		if ok {
			err = remover.RemoveVolume(ctx, v.Name)
		}
		if err != nil {
			m.log.Warn("compute container volume of an image not removed", "volume", v.Name, "err", err)
		}
	}
	mk.Volumes = nil
}
