package portal

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/hermes"
	"gpuworks.ai/cloud-agent/internal/store"
)

type gatewayStorageRuntime struct {
	cubesandbox.Provider
	observed cubesandbox.Sandbox
	accesses atomic.Int32
}

func (r *gatewayStorageRuntime) Observe(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error) {
	return r.observed, nil
}
func (r *gatewayStorageRuntime) Access(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error) {
	r.accesses.Add(1)
	return r.observed, nil
}

func TestGatewayStorageCheckedBeforeAccessAndPausedNeverResumes(t *testing.T) {
	for _, mode := range []string{"matching", "legacy-pvc", "missing-tag", "paused", "wrong-id"} {
		t.Run(mode, func(t *testing.T) {
			s, _, _ := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("storage validation dispatched native HTTP") }), false)
			ws := store.Workspace{ID: "rootfs", UserID: "owner", AgentKind: "hermes", StorageKind: store.StorageRootfsPause, DeploymentID: "deployment"}
			if err := s.Store.CreateWorkspace(context.Background(), ws); err != nil {
				t.Fatal(err)
			}
			runtime := &gatewayStorageRuntime{observed: cubesandbox.Sandbox{ID: "original", Known: true, Running: true, AgentKind: "hermes", StorageKind: store.StorageRootfsPause}}
			switch mode {
			case "legacy-pvc":
				runtime.observed.StorageKind = store.StoragePVC
			case "missing-tag":
				runtime.observed.StorageKind = ""
			case "paused":
				runtime.observed.Running = false
				runtime.observed.State = "paused"
			case "wrong-id":
				runtime.observed.ID = "other"
			}
			s.Life.Runtime = runtime
			_, err := s.gatewayAccess(context.Background(), scope(ws), "original")
			if mode == "matching" {
				if err != nil || runtime.accesses.Load() != 1 {
					t.Fatal("matching owned rootfs could not hydrate access", err)
				}
			} else if err == nil || runtime.accesses.Load() != 0 {
				t.Fatal("invalid storage or paused resource reached Access/Connect", err)
			}
		})
	}
}

func TestRecoveryStorageMismatchKeepsRunAndNeverAccessesNativeAgent(t *testing.T) {
	var native atomic.Int32
	s, _, _ := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		native.Add(1)
		t.Error("mismatched storage reached native Agent")
	}), false)
	ctx := context.Background()
	ws := store.Workspace{ID: "rootfs", UserID: "owner", AgentKind: "hermes", StorageKind: store.StorageRootfsPause, DeploymentID: "deployment"}
	if err := s.Store.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SaveLease(ctx, store.Lease{WorkspaceID: ws.ID, SandboxID: "original", OperationID: "op", State: "running", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.StartTask(ctx, store.Task{ID: "recover-rootfs", WorkspaceID: ws.ID, State: "running"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.RecordGatewayRun(ctx, "recover-rootfs", "run-owned"); err != nil {
		t.Fatal(err)
	}
	runtime := &gatewayStorageRuntime{observed: cubesandbox.Sandbox{ID: "original", Known: true, Running: true, AgentKind: "hermes", StorageKind: store.StoragePVC}}
	s.Life.Runtime = runtime
	s.Hermes = &hermes.Client{HTTP: s.Gateway.HTTP}
	if err := s.ReconcileWorkspace(ctx, ws); err == nil {
		t.Fatal("recovery accepted a different storage contract")
	}
	task, err := s.Store.TaskByID(ctx, "recover-rootfs")
	if err != nil || task.State != "running" || runtime.accesses.Load() != 0 || native.Load() != 0 {
		t.Fatal("mismatched recovery changed task or invoked native Agent", err)
	}
}
