package apps

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"gpuworks.ai/gpuworks/internal/agent/imagepull"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// ReclaimSandboxes hands the sandbox endpoint the instances that may keep
// sandbox containers: those in the desired state that ask for a sandbox. Call
// it after SetDesiredFull, when the agent knows the whole desired state.
func (m *Manager) ReclaimSandboxes(ctx context.Context) error {
	if m.cfg.Sandbox == nil {
		return nil
	}
	m.mu.Lock()
	keep := map[string]bool{}
	for id, w := range m.workers {
		if w.known && !w.removed && w.spec.Sandbox {
			keep[id] = true
		}
	}
	m.mu.Unlock()
	return m.cfg.Sandbox.Reclaim(ctx, keep)
}

// SandboxPuller pulls the images an app asks its sandbox endpoint for, on the
// node's puller (sandboxapi.ImagePuller has this shape).
type SandboxPuller struct {
	Puller ImagePuller
	Driver func() runtime.Driver
}

// Pull makes ref available locally under its own name. The server plans no
// candidates for an image an app picks at run time, so ref itself is the one
// source, pulled the way the node pulls (its proxy and registry logins).
// progress is never called after Pull returns.
func (p SandboxPuller) Pull(ctx context.Context, ref string, progress func(line string)) error {
	if p.Puller == nil || p.Driver == nil {
		return errors.New("image pulls are not available on this agent")
	}
	driver := p.Driver()
	if driver == nil {
		return errors.New("no container runtime is configured")
	}
	var mu sync.Mutex
	open := true
	defer func() {
		mu.Lock()
		open = false
		mu.Unlock()
	}()
	req := pullRequest{ref: ref, candidates: []proto.ImagePullCandidate{{Ref: ref}}, opts: imagepull.Options{NodeProxy: true}}
	launch, err := prepareImage(ctx, p.Puller, driver, req, slog.Default(), func(ev pullEvent) {
		mu.Lock()
		defer mu.Unlock()
		if open && progress != nil && ev.message != "" {
			progress(ev.message)
		}
	})
	if err != nil {
		return err
	}
	if launch != ref {
		return errors.New("image was pulled under " + launch + ", not " + ref)
	}
	return nil
}
