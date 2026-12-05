package app

import (
	"context"
	"errors"
	"time"

	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

// Only the lifecycle owns credential publication. The model callback reads the
// just-persisted generation and verifies the current deployment's bound epoch.
type deploymentPreparationError struct{ err error }

func (e *deploymentPreparationError) Error() string { return e.err.Error() }
func (e *deploymentPreparationError) Unwrap() error { return e.err }

func (l *Lifecycle) prepareRuntime(ctx context.Context, w store.Workspace, lease store.Lease, reuse bool) (cubesandbox.Sandbox, error) {
	deployment, err := l.Deployment(ctx, w)
	if err != nil {
		return cubesandbox.Sandbox{}, &deploymentPreparationError{err: err}
	}
	if (deployment.InstanceEpoch != "" && deployment.InstanceEpoch != w.Model.InstanceEpoch) || (reuse && (deployment.InstanceEpoch == "" || deployment.ID != w.DeploymentID || deployment.Model != w.Model.Model)) {
		return cubesandbox.Sandbox{}, &deploymentPreparationError{err: errors.New("current model binding does not confirm the workspace epoch and model; Gateway reuse refused")}
	}
	deployment.AgentKind = w.AgentKind
	deployment.InstanceEpoch = w.Model.InstanceEpoch
	until := int64(0)
	if reuse {
		until = lease.BrokerExpiresAt
	}
	template := l.TemplateID
	if w.AgentKind == "hermes" {
		template = l.HermesTemplateID
	}
	return l.Runtime.Create(ctx, cubesandbox.CreateRequest{Scope: cubesandbox.Scope{WorkspaceID: w.ID, OwnerID: w.UserID}, OperationID: lease.OperationID, TemplateID: template, VolumeID: w.ID, StorageKind: w.StorageKind, ExistingSandboxID: lease.SandboxID, AllowGatewayReuse: reuse, GatewayReuseUntil: until, Deployment: deployment, CPUCount: 2, MemoryMiB: 2048, TimeoutSeconds: 3600})
}

// Clock injection keeps the expiry-during-resume failure path testable without
// multi-minute sleeps. Production always uses the wall clock.
func (l *Lifecycle) credentialTime() time.Time {
	if l.credentialNow != nil {
		return l.credentialNow()
	}
	return time.Now()
}
