package computecontainers

import (
	"context"
	"errors"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// registryDriver is a runtime that can name and push images.
type registryDriver struct{ *fakeDriver }

func (d registryDriver) TagImage(ctx context.Context, source, target string) error {
	if err := d.enter(ctx, "tag"); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	labels, ok := d.images[source]
	if !ok {
		return errors.New("Error response from daemon: No such image: " + source)
	}
	d.images[target] = labels
	return nil
}

func (d registryDriver) PushImage(ctx context.Context, ref string) error {
	d.mu.Lock()
	_, ok := d.images[ref]
	d.mu.Unlock()
	if !ok {
		return errors.New("An image does not exist locally with the tag: " + ref)
	}
	return d.enter(ctx, "push "+ref)
}

func TestASavedImageIsPushedInTheBackground(t *testing.T) {
	const target = "r.example.com/a:cc-1"
	ref := proto.ComputeContainerSnapshotRef("cc-0123456789ab", 1)
	h := newHarness(t)
	h.m.cfg.Driver = func() runtime.Driver { return registryDriver{h.d} }
	h.d.images[ref] = map[string]string{}
	ask := func() proto.ComputeContainerImagePushStatus {
		t.Helper()
		got, err := h.m.PushImage(proto.ComputeContainerImagePushParams{Ref: ref, Target: target})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	ended := func() proto.ComputeContainerImagePushStatus {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if got := ask(); got.State != proto.ComputeContainerImagePushRunning {
				return got
			}
		}
		t.Fatal("the push does not end")
		return proto.ComputeContainerImagePushStatus{}
	}

	wait := make(chan struct{})
	h.d.with(func() { h.d.block["push "+target] = wait })
	for range 3 { // asking again starts no second push
		if got := ask(); got.State != proto.ComputeContainerImagePushRunning {
			t.Fatalf("%+v", got)
		}
	}
	close(wait)
	if got := ended(); got != (proto.ComputeContainerImagePushStatus{State: proto.ComputeContainerImagePushDone}) || h.d.count("push "+target) != 1 {
		t.Fatalf("%+v after %d pushes", got, h.d.count("push "+target))
	}
	h.d.with(func() {
		if _, named := h.d.images[target]; named {
			t.Error("the image keeps the registry's name")
		}
		if _, there := h.d.images[ref]; !there {
			t.Error("the image is gone")
		}
		h.d.fail["push "+target] = errors.New("denied: requested access to the resource is denied")
	})

	// The outcome was told; one more request is one more push.
	ask()
	if got := ended(); got.State != proto.ComputeContainerImagePushFailed || got.Message != "denied: requested access to the resource is denied" {
		t.Fatalf("%+v", got)
	}

	for _, p := range []proto.ComputeContainerImagePushParams{{Ref: "ubuntu:24.04", Target: target}, {Ref: ref}, {Ref: ref, Target: ref}} {
		if got, err := h.m.PushImage(p); err == nil {
			t.Errorf("%+v answered %+v", p, got)
		}
	}
}

// A saved image pulled from the registry keeps the platform's name alone, by
// which it is deleted; a mirror's name of any other image may be in use.
func TestASavedImagePulledFromTheRegistryDropsTheRegistrysName(t *testing.T) {
	const source = "r.example.com/a:cc-1"
	for image, kept := range map[string]bool{proto.ComputeContainerSnapshotRef("cc-0123456789ab", 1): false, "example/other:1": true} {
		h := newHarness(t)
		h.m.cfg.Driver = func() runtime.Driver { return registryDriver{h.d} }
		spec := h.spec()
		spec.Image, spec.ImagePullCandidates = image, []proto.ImagePullCandidate{{Ref: source}}
		h.apply(spec)
		h.rec.state(t, proto.ComputeContainerRunning, "")
		h.d.with(func() {
			if _, there := h.d.images[image]; !there {
				t.Errorf("%s is not on the node", image)
			}
			if _, there := h.d.images[source]; there != kept {
				t.Errorf("%s: the registry's name is there: %v, want %v", image, there, kept)
			}
		})
	}
}
