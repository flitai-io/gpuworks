package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

type storageRuntime struct {
	cubesandbox.Provider
	observed cubesandbox.Sandbox
	creates  atomic.Int32
	existing string
	storage  string
}

func (f *storageRuntime) Observe(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error) {
	return f.observed, nil
}
func (f *storageRuntime) Reconcile(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error) {
	return f.observed, nil
}
func (f *storageRuntime) Create(_ context.Context, q cubesandbox.CreateRequest) (cubesandbox.Sandbox, error) {
	f.creates.Add(1)
	f.existing = q.ExistingSandboxID
	f.storage = q.StorageKind
	result := f.observed
	result.Running = true
	result.State = "running"
	return result, nil
}

func rootfsWorkspace(t *testing.T, l *Lifecycle) store.Workspace {
	t.Helper()
	ctx := context.Background()
	w := store.Workspace{ID: "hermes-rootfs", UserID: "owner", AgentKind: "hermes", StorageKind: store.StorageRootfsPause, DeploymentID: "deploy", Model: store.ModelSnapshot{Model: "bound", InstanceEpoch: "epoch", ContextWindow: 16384, MaxOutputTokens: 2048}}
	if err := l.Store.CreateWorkspace(ctx, w); err != nil {
		t.Fatal(err)
	}
	l.HermesTemplateID = "rootfs-template"
	return w
}
func TestRootfsStoppedWakeKeepsExistingSandboxAndStorageBinding(t *testing.T) {
	l, _, _ := setup(t)
	w := rootfsWorkspace(t, l)
	f := &storageRuntime{observed: cubesandbox.Sandbox{ID: "original", OperationID: "original-op", OwnerID: "owner", WorkspaceID: w.ID, Known: true, Running: false, State: "paused", AgentKind: "hermes", StorageKind: store.StorageRootfsPause}}
	l.Runtime = f
	if err := l.Store.SaveLease(context.Background(), store.Lease{WorkspaceID: w.ID, SandboxID: "original", OperationID: "original-op", State: "stopped"}); err != nil {
		t.Fatal(err)
	}
	lease, err := l.Wake(context.Background(), w)
	if err != nil || lease.SandboxID != "original" || lease.OperationID != "original-op" || f.creates.Load() != 1 || f.existing != "original" || f.storage != store.StorageRootfsPause {
		t.Fatal("rootfs resume lost immutable identity", err)
	}
}
func TestRootfsMissingOrLegacyLeaseCannotResumeOrCreate(t *testing.T) {
	for _, state := range []string{"stopped", "running", "unknown"} {
		for _, mode := range []string{"missing", "legacy-pvc"} {
			t.Run(state+"/"+mode, func(t *testing.T) {
				l, _, _ := setup(t)
				w := rootfsWorkspace(t, l)
				f := &storageRuntime{observed: cubesandbox.Sandbox{ID: "original", Known: mode != "missing", State: "paused", AgentKind: "hermes"}}
				l.Runtime = f
				before := store.Lease{WorkspaceID: w.ID, SandboxID: "original", OperationID: "original-op", State: state, BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}
				if err := l.Store.SaveLease(context.Background(), before); err != nil {
					t.Fatal(err)
				}
				if _, err := l.Wake(context.Background(), w); err == nil || f.creates.Load() != 0 {
					t.Fatal("rootfs disappearance/mismatch allocated or resumed a replacement", err)
				}
				after, err := l.Store.Lease(context.Background(), w.ID)
				if err != nil || after.SandboxID != before.SandboxID || after.OperationID != before.OperationID {
					t.Fatal("failed binding check lost original lease", err)
				}
			})
		}
	}
}
func TestRootfsFirstCreateRequiresPositiveRuntimeStorageTag(t *testing.T) {
	l, _, _ := setup(t)
	w := rootfsWorkspace(t, l)
	f := &storageRuntime{observed: cubesandbox.Sandbox{ID: "retained", Known: true, Running: true, AgentKind: "hermes"}}
	l.Runtime = f
	if _, err := l.Wake(context.Background(), w); err == nil {
		t.Fatal("untagged newly allocated home was accepted as rootfs")
	}
	lease, err := l.Store.Lease(context.Background(), w.ID)
	if err != nil || lease.SandboxID != "retained" || lease.State != "configuring" {
		t.Fatal("mismatched allocated resource was forgotten", err)
	}
}
