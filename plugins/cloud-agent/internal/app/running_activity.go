package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"gpuworks.ai/cloud-agent/internal/store"
)

// RunningActivity never creates, observes, resumes or reconfigures a runtime.
// Admission and release share the workspace lock used by idle/drain. Validation
// sees the exact lease snapshot protected by the acquired activity reference.
func (l *Lifecycle) RunningActivity(ctx context.Context, workspace store.Workspace, validate func(store.Lease) error) (store.Lease, func(), error) {
	l.operationMu.RLock()
	defer l.operationMu.RUnlock()
	key := l.lock(workspace.ID)
	key.mu.Lock()
	defer key.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return store.Lease{}, nil, err
	}
	if l.draining.Load() {
		return store.Lease{}, nil, errors.New("plugin is draining")
	}
	lease, err := l.Store.RunningLease(ctx, workspace.ID, workspace.UserID)
	if err != nil {
		return lease, nil, err
	}
	if validate != nil {
		if err = validate(lease); err != nil {
			return lease, nil, err
		}
	}
	key.active++
	var once sync.Once
	release := func() {
		once.Do(func() {
			key.mu.Lock()
			defer key.mu.Unlock()
			key.active--
			releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			current, err := l.Store.Lease(releaseCtx, workspace.ID)
			if err == nil {
				current.LastActive = time.Now().Unix()
				_ = l.Store.SaveLease(releaseCtx, current)
			}
		})
	}
	return lease, release, nil
}
