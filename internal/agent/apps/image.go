package apps

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"gpuworks.ai/gpuworks/internal/agent/imagepull"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// ImagePuller walks an image's pull candidates until one works
// (*imagepull.Puller, the node's one puller, shared with instances so what
// one pull learns about a registry steers the next).
type ImagePuller interface {
	Walk(ctx context.Context, driver runtime.Driver, cands []proto.ImagePullCandidate, opts imagepull.Options, h imagepull.Hooks) (imagepull.Result, error)
}

// pullEvent is one visible step of making an image available.
type pullEvent struct {
	message     string
	fraction    float64
	done, total int64
}

// pullRequest is an image to make available locally.
type pullRequest struct {
	// ref is the canonical reference the workload names.
	ref string
	// candidates are its sources in the order to try them; the server plans
	// them and they are authoritative.
	candidates []proto.ImagePullCandidate
	opts       imagepull.Options
}

// prepareImage makes req.ref available locally and returns the reference to
// launch from, reporting each step through report. An image already present
// is used as it is. Otherwise the candidates are pulled in order; a candidate
// pulled under another name is tagged as req.ref, except for a digest-pinned
// req.ref, which a runtime cannot tag: that candidate is launched as it is,
// and for the same reason a present candidate of a digest-pinned image
// satisfies it. This follows the instance engine's image preparation, minus
// importing images from another runtime, which apps do not do.
func prepareImage(ctx context.Context, puller ImagePuller, driver runtime.Driver, req pullRequest, log *slog.Logger, report func(pullEvent)) (string, error) {
	if puller == nil {
		return "", errors.New("image pulls are not available on this agent")
	}
	local := []string{req.ref}
	pinned := imageDigest(req.ref) != ""
	if pinned {
		for _, c := range req.candidates {
			if ref := strings.TrimSpace(c.Ref); ref != "" && ref != req.ref {
				local = append(local, ref)
			}
		}
	}
	report(pullEvent{message: "checking whether the image is already available"})
	if ref, found, err := firstLocalImage(ctx, driver, local); found {
		report(pullEvent{message: "image is already available locally" + launchNote(req.ref, ref), fraction: 1})
		return ref, nil
	} else if errors.Is(err, runtime.ErrRuntimeUnavailable) {
		return "", err
	} else if err != nil {
		log.Warn("runtime image check failed", "image", req.ref, "runtime", driver.Name(), "err", err)
	}

	launch := ""
	res, err := puller.Walk(ctx, driver, req.candidates, req.opts, imagepull.Hooks{
		Attempt: func(ref string) { report(pullEvent{message: "pulling " + ref}) },
		Line: func(ref, _ string, s imagepull.Snapshot, changed bool) {
			if changed {
				report(pullEvent{message: pullMessage(ref, s), fraction: s.Fraction, done: s.Done, total: s.Total})
			}
		},
		Heartbeat: func(ref string, s imagepull.Snapshot) {
			report(pullEvent{message: pullMessage(ref, s), fraction: s.Fraction, done: s.Done, total: s.Total})
		},
		Failed: func(ref string, err error) {
			log.Warn("image source failed", "image", req.ref, "runtime", driver.Name(), "ref", ref, "err", err)
			if !errors.Is(err, runtime.ErrRuntimeUnavailable) {
				report(pullEvent{message: "image source failed: " + ref + ": " + err.Error()})
			}
		},
		Pulled: func(ctx context.Context, ref string) error {
			if ref == req.ref || pinned {
				launch = ref
				return nil
			}
			tagger, ok := driver.(interface {
				TagImage(context.Context, string, string) error
			})
			if !ok {
				return errors.New("runtime does not support canonical image tagging")
			}
			if err := tagger.TagImage(ctx, ref, req.ref); err != nil {
				return errors.New("canonical image tag failed: " + err.Error())
			}
			launch = req.ref
			return nil
		},
		// A pull can fail after it delivered what the app needs.
		Recovered: func(ctx context.Context) (string, bool) {
			ref, ok, _ := firstLocalImage(ctx, driver, local)
			return ref, ok
		},
	})
	if err != nil {
		return "", err
	}
	if res.Recovered {
		launch = res.Ref
	}
	report(pullEvent{message: "image pulled" + launchNote(req.ref, launch), fraction: 1})
	return launch, nil
}

// imageDigest is the "sha256:<hex>" a reference pins, or "" for a tag-only
// reference.
func imageDigest(ref string) string {
	at := strings.LastIndexByte(ref, '@')
	if at < 0 {
		return ""
	}
	digest := strings.ToLower(strings.TrimSpace(ref[at+1:]))
	if !strings.HasPrefix(digest, "sha256:") || len(digest) == len("sha256:") {
		return ""
	}
	return digest
}

// firstLocalImage returns the first of refs the runtime holds. A failed check
// proves nothing about absence: the first error comes back with found=false.
func firstLocalImage(ctx context.Context, driver runtime.Driver, refs []string) (ref string, found bool, err error) {
	var firstErr error
	for _, ref := range refs {
		present, err := driver.ImageExists(ctx, ref)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if present {
			return ref, true, nil
		}
	}
	return "", false, firstErr
}

// pullMessage names the source being pulled; a runtime line follows only
// when there are no byte counters to show progress.
func pullMessage(ref string, s imagepull.Snapshot) string {
	switch {
	case s.Phase == proto.PhaseImageExtract && s.Message != "":
		return s.Message
	case s.Total > 0 || s.Message == "":
		return "pulling " + ref
	default:
		return "pulling " + ref + ": " + s.Message
	}
}

// launchNote names the reference a container is launched from when that is
// not the app's own image.
func launchNote(image, launch string) string {
	if launch == "" || launch == image {
		return ""
	}
	return "; launching from " + launch
}
