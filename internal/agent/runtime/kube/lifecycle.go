package kube

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/runtime/kube/kubeapi"
)

func shouldCleanupLaunchCtx(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), runtime.ErrLaunchCancelled) || errors.Is(ctx.Err(), context.DeadlineExceeded)
}

func (d *Driver) cleanupPendingPod(ctx context.Context, name string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_ = d.Remove(cleanupCtx, name)
}

func (d *Driver) waitGone(ctx context.Context, id string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		var p kubeapi.Pod
		err := d.o.API.Get(ctx, kubeapi.PodPath(d.o.Namespace, id), &p)
		if kubeapi.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("pod %s is still terminating after %s", id, limit)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.o.Poll):
		}
	}
}
