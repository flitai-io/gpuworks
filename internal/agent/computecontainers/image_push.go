package computecontainers

import (
	"context"
	"fmt"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

const (
	// pushTimeout bounds a push: tens of GiB over a slow line take hours.
	pushTimeout = 12 * time.Hour
	// pushKept is how long an outcome nobody asked for is kept.
	pushKept = time.Hour
)

// imagePushes are the saved images this node pushes to a registry, by target.
type imagePushes struct {
	mu       sync.Mutex
	byTarget map[string]*imagePush
}

type imagePush struct {
	status proto.ComputeContainerImagePushStatus
	ended  time.Time // zero while it runs
}

// ask answers how the push to target goes. begun: there was none, and the
// caller is to do it.
func (p *imagePushes) ask(target string) (status proto.ComputeContainerImagePushStatus, begun bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, old := range p.byTarget {
		if !old.ended.IsZero() && time.Since(old.ended) > pushKept {
			delete(p.byTarget, key)
		}
	}
	if one := p.byTarget[target]; one != nil {
		if !one.ended.IsZero() {
			delete(p.byTarget, target)
		}
		return one.status, false
	}
	if p.byTarget == nil {
		p.byTarget = map[string]*imagePush{}
	}
	one := &imagePush{status: proto.ComputeContainerImagePushStatus{State: proto.ComputeContainerImagePushRunning}}
	p.byTarget[target] = one
	return one.status, true
}

func (p *imagePushes) end(target string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	one := p.byTarget[target]
	one.ended = time.Now()
	one.status = proto.ComputeContainerImagePushStatus{State: proto.ComputeContainerImagePushDone}
	if err != nil {
		one.status = proto.ComputeContainerImagePushStatus{State: proto.ComputeContainerImagePushFailed, Message: boundMessage(err.Error())}
	}
}

// PushImage pushes a saved image in the background and says how it goes.
func (m *Manager) PushImage(p proto.ComputeContainerImagePushParams) (proto.ComputeContainerImagePushStatus, error) {
	if !proto.IsComputeContainerImage(p.Ref) || p.Target == "" || proto.IsComputeContainerImage(p.Target) {
		return proto.ComputeContainerImagePushStatus{}, fmt.Errorf("cannot push %q as %q", p.Ref, p.Target)
	}
	status, begun := m.pushes.ask(p.Target)
	if begun {
		m.wg.Go(func() {
			ctx, cancel := context.WithTimeout(m.ctx, pushTimeout)
			defer cancel()
			err := m.cfg.Puller.Push(ctx, m.cfg.Driver(), p.Ref, p.Target)
			if err != nil {
				m.log.Warn("saved image not pushed", "image", p.Ref, "target", p.Target, "err", err)
			}
			m.pushes.end(p.Target, err)
		})
	}
	return status, nil
}
