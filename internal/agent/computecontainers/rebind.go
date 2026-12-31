package computecontainers

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// flattenLayers is the image depth from which a rebind must flatten rather
// than add one more layer: the overlay storage drivers stop at about 125.
const flattenLayers = 100

// rebind changes the cards or the network of the stopped container: its writable layer is
// committed to the binding image, the container removed and created again
// from that image with the new ones and the volumes its image declares. Everything that can refuse is asked
// before the old container goes.
func (w *worker) rebind(ctx context.Context, driver runtime.Driver, name string, spec proto.ComputeContainer, mk marker) error {
	refuse := func(what string, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &failure{proto.ErrorComputeContainerRebind, what + ": " + err.Error()}
	}
	if err := checkLimits(spec); err != nil {
		return err
	}
	image := proto.ComputeContainerBindingImage(w.id, spec.Binding)
	if _, _, err := w.workload(ctx, spec, mk.Image, mk.GrantEnv); err != nil {
		return err
	}
	commit, err := w.committer(ctx, driver, name)
	if err != nil {
		return refuse("save the container to make it again", err)
	}
	volumes, err := imageVolumes(ctx, driver, name)
	if err != nil {
		return refuse("keep the files in the volumes of the container's image", err)
	}
	w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerStarting, Message: "making the container again for its new cards or network, with its files"}, 0, 0)
	if err := w.m.ensureNetworkFor(ctx, driver, spec); err != nil {
		return err
	}
	// Recorded before the commit: a delete removes it whatever happens next.
	if !slices.Contains(mk.BindingImages, image) {
		mk.BindingImages = append(mk.BindingImages, image)
		if err := w.m.writeMarker(w.id, mk); err != nil {
			return refuse("record the binding image", err)
		}
	}
	if err := commit(ctx, image); err != nil {
		return refuse("save the container to make it again", err)
	}
	mk.Generation, mk.RebindImage, mk.Volumes = spec.Generation, image, volumes
	if err := w.m.writeMarker(w.id, mk); err != nil {
		return refuse("record the binding image", err)
	}
	if err := driver.Remove(ctx, name); err != nil {
		return refuse("remove the old container", err)
	}
	w.setExists(false)
	return w.create(ctx, driver, spec, mk, image)
}

// committer is how the stopped container is saved to an image: one more
// layer, or flattened when its image is already deep. A depth that cannot be
// read refuses: an image over the runtime's limit could not run again.
func (w *worker) committer(ctx context.Context, driver runtime.Driver, name string) (func(context.Context, string) error, error) {
	counter, ok := driver.(runtime.ImageLayerCounter)
	if !ok {
		return nil, fmt.Errorf("this node's runtime cannot count an image's layers")
	}
	layers, err := counter.ContainerImageLayers(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("count the image's layers: %w", err)
	}
	if layers >= flattenLayers {
		flattener, ok := driver.(runtime.Flattener)
		if !ok {
			return nil, fmt.Errorf("the container's image has %d layers, and this node cannot flatten an image; "+
				"start the compute container on the cards it was created with, or recreate it", layers)
		}
		return func(ctx context.Context, ref string) error { return flattener.Flatten(ctx, name, ref) }, nil
	}
	committer, ok := driver.(runtime.Committer)
	if !ok {
		return nil, fmt.Errorf("this node's runtime cannot commit a container")
	}
	return func(ctx context.Context, ref string) error { return committer.Commit(ctx, name, ref, false) }, nil
}

// isBindingImage reports whether image is one of compute container id's binding
// images (proto.ComputeContainerBindingImage), the only images a rebind removes.
func isBindingImage(id, image string) bool {
	rest, ok := strings.CutPrefix(image, proto.ComputeContainerBindingRepository+":"+id+"-b")
	return ok && rest != ""
}

// dropBindingImages removes the compute container's binding images but keep. One the
// runtime will not remove is logged and forgotten.
func (m *Manager) dropBindingImages(ctx context.Context, driver runtime.Driver, mk *marker, keep string) {
	var kept []string
	for _, image := range mk.BindingImages {
		if image == keep {
			kept = append(kept, image)
			continue
		}
		removeImage(ctx, driver, image, m.log)
	}
	mk.BindingImages = kept
}

// removeImage deletes a local image or name the agent made, when the runtime can.
func removeImage(ctx context.Context, driver runtime.Driver, image string, log *slog.Logger) {
	remover, ok := driver.(runtime.ImageRemover)
	if !ok {
		return
	}
	if err := remover.RemoveImage(ctx, image); err != nil {
		log.Warn("compute container image not removed", "image", image, "err", err)
	}
}

// discard removes the container and the binding images of the compute container (a
// recreate or a delete) and forgets the marker's container.
func (w *worker) discard(ctx context.Context, driver runtime.Driver, name string, mk *marker) error {
	if err := driver.Stop(ctx, name); err != nil {
		w.m.log.Warn("compute container stop failed; removing it forcibly", "compute_container", w.id, "err", err)
	}
	if volumes, err := imageVolumes(ctx, driver, name); err == nil {
		mk.Volumes = volumes
	} else {
		w.m.log.Warn("volumes of the compute container's image unknown", "compute_container", w.id, "err", err)
	}
	if err := driver.Remove(ctx, name); err != nil {
		return err
	}
	w.setExists(false)
	w.m.dropVolumes(ctx, driver, mk)
	for _, image := range []string{mk.Image, mk.RebindImage} {
		if isBindingImage(w.id, image) && !slices.Contains(mk.BindingImages, image) {
			mk.BindingImages = append(mk.BindingImages, image)
		}
	}
	w.m.dropBindingImages(ctx, driver, mk, "")
	mk.Creating, mk.Created, mk.Image, mk.RebindImage, mk.GrantEnv, mk.GPUIndexes, mk.GPUIdents = false, false, "", "", nil, nil, nil
	return w.m.writeMarker(w.id, *mk)
}

// remove deletes the compute container: its container, binding images and access
// files, then reports Removed. The data volume is kept.
func (w *worker) remove(ctx context.Context, driver runtime.Driver, spec proto.ComputeContainer, mk marker) time.Duration {
	if driver == nil {
		return w.m.cfg.Backoff
	}
	name := ContainerName(w.id)
	st, err := driver.Status(ctx, name)
	if err != nil {
		return w.m.cfg.Backoff
	}
	if st.Exists {
		w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerDeleting}, 0, 0)
		if err := w.discard(ctx, driver, name, &mk); err != nil {
			w.m.log.Warn("compute container removal pending", "compute_container", w.id, "err", err)
			return w.m.cfg.Backoff
		}
	} else {
		w.setExists(false)
		w.m.dropVolumes(ctx, driver, &mk)
		w.m.dropBindingImages(ctx, driver, &mk, "")
	}
	if err := w.m.closeVolume(ctx, spec); err != nil {
		w.m.log.Warn("data volume of a deleted compute container not closed yet", "compute_container", w.id, "err", err)
		return w.m.cfg.Backoff
	}
	if err := w.m.removeAccess(w.id); err != nil {
		w.m.log.Warn("compute container access files not removed", "compute_container", w.id, "err", err)
		return w.m.cfg.Backoff
	}
	w.m.dropMarker(w.id)
	// First out of the list: once told, the server may ask for the volume's
	// files, which a compute container still listed would hold on to.
	w.leave()
	w.m.leftHostNetwork(ctx)
	w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerDeleting, Removed: true}, 0, 0)
	return -1
}
