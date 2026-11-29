package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

func credentialOnlyChange(old, next config) bool {
	if old.Cube.APIKey == next.Cube.APIKey {
		return false
	}
	old.Cube.APIKey = next.Cube.APIKey
	return reflect.DeepEqual(old, next)
}

func rotationQuiescent(ctx context.Context, db *store.Store, leases []store.Lease) error {
	for _, lease := range leases {
		if lease.State != "stopped" {
			return errors.New("credential rotation requires all sandbox leases stopped")
		}
		active, err := db.ActiveTasks(ctx, lease.WorkspaceID)
		if err != nil {
			return err
		}
		if active {
			return errors.New("credential rotation requires no active or unknown tasks")
		}
	}
	return nil
}

type rotationObserver interface {
	Observe(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error)
}

// Called after the old lifecycle's drain barrier. Candidate credentials must
// prove access to every original paused sandbox before publishing the runtime.
func verifyCredentialRotation(ctx context.Context, db *store.Store, candidate rotationObserver) error {
	leases, err := db.Leases(ctx)
	if err != nil {
		return err
	}
	if err = rotationQuiescent(ctx, db, leases); err != nil {
		return err
	}
	for _, lease := range leases {
		workspace, err := db.WorkspaceByID(ctx, lease.WorkspaceID)
		if err != nil {
			return err
		}
		observed, err := candidate.Observe(ctx, cubesandbox.Scope{WorkspaceID: workspace.ID, OwnerID: workspace.UserID}, lease.SandboxID)
		if err != nil {
			return fmt.Errorf("credential rotation sandbox verification: %w", err)
		}
		if !observed.Known || observed.Running || observed.ID != lease.SandboxID || observed.WorkspaceID != workspace.ID || observed.OwnerID != workspace.UserID {
			return errors.New("credential rotation could not confirm original paused sandbox ownership")
		}
	}
	return nil
}
