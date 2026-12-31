package computecontainers

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"gpuworks.ai/gpuworks/internal/agent/imagepull"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// pull makes the compute container's image available and returns the reference to
// launch.
func (w *worker) pull(ctx context.Context, driver runtime.Driver, spec proto.ComputeContainer) (string, error) {
	report := func(st proto.ComputeContainerStatus) {
		st.State = proto.ComputeContainerPulling
		w.report(spec, st, 0, 0)
	}
	launch, err := prepareImage(ctx, w.m.cfg.Puller, driver, spec.Image, spec.ImagePullCandidates, w.m.log.With("compute_container", w.id), report)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &failure{proto.ErrorComputeContainerImagePull, err.Error()}
	}
	return launch, ctx.Err()
}

// prepareImage makes image available locally and returns the reference to
// launch from. An image already present is used as it is. Otherwise the
// candidates are pulled in order; one pulled under another name is tagged as
// image, except for a digest-pinned image, which a runtime cannot tag: that
// candidate is launched as it is, and for the same reason a present candidate
// of a digest-pinned image satisfies it.
func prepareImage(ctx context.Context, puller ImagePuller, driver runtime.Driver, image string, candidates []proto.ImagePullCandidate,
	log *slog.Logger, report func(proto.ComputeContainerStatus)) (string, error) {
	if len(candidates) == 0 {
		candidates = []proto.ImagePullCandidate{{Ref: image}}
	}
	local := []string{image}
	pinned := strings.Contains(image, "@sha256:")
	if pinned {
		for _, c := range candidates {
			if ref := strings.TrimSpace(c.Ref); ref != "" && ref != image {
				local = append(local, ref)
			}
		}
	}
	if ref, found, err := imagepull.FirstLocal(ctx, driver, local); found {
		return ref, nil
	} else if errors.Is(err, runtime.ErrRuntimeUnavailable) {
		return "", err
	} else if err != nil {
		log.Warn("runtime image check failed", "image", image, "runtime", driver.Name(), "err", err)
	}
	progress := func(ref string, s imagepull.Snapshot) {
		message := "pulling " + ref
		if s.Total == 0 && s.Message != "" {
			message += ": " + s.Message
		}
		report(proto.ComputeContainerStatus{Message: message, Progress: s.Fraction, BytesDone: s.Done, BytesTotal: s.Total})
	}
	launch := ""
	opts := imagepull.Options{LaunchIntent: true, NodeProxy: true}
	res, err := puller.Walk(ctx, driver, candidates, opts, imagepull.Hooks{
		Attempt: func(ref string) { report(proto.ComputeContainerStatus{Message: "pulling " + ref}) },
		Line: func(ref, _ string, s imagepull.Snapshot, changed bool) {
			if changed {
				progress(ref, s)
			}
		},
		Heartbeat: progress,
		Failed: func(ref string, err error) {
			log.Warn("image source failed", "image", image, "runtime", driver.Name(), "ref", ref, "err", err)
		},
		Pulled: func(ctx context.Context, ref string) error {
			if ref == image || pinned {
				launch = ref
				return nil
			}
			tagger, ok := driver.(runtime.ImageTagger)
			if !ok {
				return errors.New("runtime does not support canonical image tagging")
			}
			if err := tagger.TagImage(ctx, ref, image); err != nil {
				return errors.New("canonical image tag failed: " + err.Error())
			}
			launch = image
			if proto.IsComputeContainerImage(image) {
				// Deleting a saved image names it by image alone: under a
				// second name its files would stay.
				removeImage(ctx, driver, ref, log)
			}
			return nil
		},
		// A pull can fail after it delivered what is needed.
		Recovered: func(ctx context.Context) (string, bool) {
			ref, ok, _ := imagepull.FirstLocal(ctx, driver, local)
			return ref, ok
		},
	})
	if err != nil {
		return "", err
	}
	if res.Recovered {
		launch = res.Ref
	}
	return launch, nil
}

// ImageProgram serves proto.RPCComputeContainerImageProgram: from the image
// itself where the node has it, else from a registry.
func (m *Manager) ImageProgram(ctx context.Context, p proto.ComputeContainerImageProgramParams) (proto.ComputeContainerImageProgramResult, error) {
	var out proto.ComputeContainerImageProgramResult
	driver := m.cfg.Driver()
	if inspector, ok := driver.(runtime.ImageInspector); ok {
		if in, err := inspector.InspectImage(ctx, p.Image); err == nil {
			out.Entrypoint, out.Cmd = in.Entrypoint, in.Cmd
			return out, nil
		}
	}
	candidates := p.ImagePullCandidates
	if len(candidates) == 0 {
		candidates = []proto.ImagePullCandidate{{Ref: p.Image}}
	}
	var err error
	out.Entrypoint, out.Cmd, err = m.cfg.Puller.Program(ctx, driver, candidates)
	return out, err
}
