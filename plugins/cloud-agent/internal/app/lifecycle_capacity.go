package app

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"gpuworks.ai/cloud-agent/internal/store"
)

// capacityFor runs under createMu and the requesting workspace lock. Never wait
// on another workspace lock here: another wake can already hold it while waiting
// for createMu. Only idle, unreferenced running leases can be saved under demand.
func (l *Lifecycle) capacityFor(ctx context.Context, target string, capacity int) error {
	leases, err := l.Store.Leases(ctx)
	if err != nil {
		return err
	}
	occupied := 0
	var candidates []store.Lease
	for _, lease := range leases {
		if lease.WorkspaceID == target || lease.State == "stopped" {
			continue
		}
		occupied++
		if lease.State == "running" {
			candidates = append(candidates, lease)
		}
	}
	if occupied < capacity {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].LastActive == candidates[j].LastActive {
			return candidates[i].WorkspaceID < candidates[j].WorkspaceID
		}
		return candidates[i].LastActive < candidates[j].LastActive
	})
	var failures []error
	for _, candidate := range candidates {
		if err = ctx.Err(); err != nil {
			return err
		}
		key := l.lock(candidate.WorkspaceID)
		if !key.mu.TryLock() {
			continue
		}
		// reapLocked rereads state, queued/running/unknown tasks and activity
		// under this same lock, then verifies provider activity and persistence.
		err = l.reapLocked(ctx, candidate.WorkspaceID, key, false, true)
		if err == nil {
			var current store.Lease
			current, err = l.Store.Lease(ctx, candidate.WorkspaceID)
			if err == nil && current.State == "stopped" {
				occupied--
			}
		}
		key.mu.Unlock()
		if err != nil {
			failures = append(failures, err)
		}
		if occupied < capacity {
			return nil
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%w: saving idle capacity was not confirmed: %v", ErrCapacity, errors.Join(failures...))
	}
	return ErrCapacity
}
