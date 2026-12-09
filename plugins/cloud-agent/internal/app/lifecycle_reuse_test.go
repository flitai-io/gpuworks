package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

type warmRuntime struct {
	cubesandbox.Provider
	observed  cubesandbox.Sandbox
	requests  []cubesandbox.CreateRequest
	during    func(cubesandbox.CreateRequest)
	stops     int
	createErr error
}

func (f *warmRuntime) Observe(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error) {
	return f.observed, nil
}
func (f *warmRuntime) Reconcile(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error) {
	return f.observed, nil
}
func (f *warmRuntime) Create(_ context.Context, q cubesandbox.CreateRequest) (cubesandbox.Sandbox, error) {
	f.requests = append(f.requests, q)
	if f.during != nil {
		f.during(q)
	}
	if f.createErr != nil {
		return f.observed, f.createErr
	}
	f.observed.Running = true
	f.observed.State = "running"
	return f.observed, nil
}
func (f *warmRuntime) Persist(_ context.Context, _ cubesandbox.Scope, id string) (cubesandbox.PersistResult, error) {
	return cubesandbox.PersistResult{Confirmed: true, SandboxID: id, SavedAt: time.Now()}, nil
}
func (f *warmRuntime) Stop(context.Context, cubesandbox.Scope, string, cubesandbox.PersistResult) error {
	f.stops++
	f.observed.Running = false
	f.observed.State = "paused"
	return nil
}

func warmFixture(t *testing.T, state string) (*Lifecycle, store.Workspace, *warmRuntime, store.Lease) {
	t.Helper()
	l, _, _ := setup(t)
	w := rootfsWorkspace(t, l)
	f := &warmRuntime{observed: cubesandbox.Sandbox{ID: "original", OperationID: "original-op", OwnerID: w.UserID, WorkspaceID: w.ID, AgentKind: "hermes", StorageKind: store.StorageRootfsPause, Known: true, Running: state == "running", State: "paused"}}
	l.Runtime = f
	lease := store.Lease{WorkspaceID: w.ID, SandboxID: "original", OperationID: "original-op", State: state, LastActive: time.Now().Add(-time.Hour).Unix(), BrokerGeneration: "retained-generation", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}
	if err := l.Store.SaveLease(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	l.Deployment = func(ctx context.Context, ws store.Workspace) (cubesandbox.Deployment, error) {
		current, err := l.Store.Lease(ctx, ws.ID)
		if err != nil {
			return cubesandbox.Deployment{}, err
		}
		if current.State != "starting" {
			return cubesandbox.Deployment{}, errors.New("credential was exposed before preparation")
		}
		return cubesandbox.Deployment{ID: ws.DeploymentID, Model: ws.Model.Model, InstanceEpoch: ws.Model.InstanceEpoch, APIKey: "key-" + current.BrokerGeneration}, nil
	}
	return l, w, f, lease
}

func TestHermesIdlePauseRetainsDeadlineAndWarmResumeReusesCredential(t *testing.T) {
	l, w, f, before := warmFixture(t, "running")
	if err := l.Reap(context.Background()); err != nil {
		t.Fatal(err)
	}
	paused, err := l.Store.Lease(context.Background(), w.ID)
	if err != nil || paused.State != "stopped" || paused.BrokerGeneration != before.BrokerGeneration || paused.BrokerExpiresAt != before.BrokerExpiresAt {
		t.Fatal("idle pause extended or revoked the retained deadline", err)
	}
	after, err := l.Wake(context.Background(), w)
	if err != nil || after.State != "running" || after.BrokerGeneration != before.BrokerGeneration || after.BrokerExpiresAt != before.BrokerExpiresAt || len(f.requests) != 1 {
		t.Fatal("eligible resume did not retain exact credential", err)
	}
	request := f.requests[0]
	if !request.AllowGatewayReuse || request.GatewayReuseUntil != before.BrokerExpiresAt || request.ExistingSandboxID != before.SandboxID || request.OperationID != before.OperationID || request.Deployment.InstanceEpoch != w.Model.InstanceEpoch || request.Deployment.APIKey != "key-"+before.BrokerGeneration {
		t.Fatal("warm request lost its binding or original deadline")
	}
}
func TestHermesForceDrainRevokesRunningAndAlreadyStoppedCredentials(t *testing.T) {
	for _, state := range []string{"running", "stopped"} {
		t.Run(state, func(t *testing.T) {
			l, w, f, _ := warmFixture(t, state)
			if err := l.Drain(context.Background()); err != nil {
				t.Fatal(err)
			}
			lease, err := l.Store.Lease(context.Background(), w.ID)
			if err != nil || lease.State != "stopped" || lease.BrokerGeneration != "" || lease.BrokerExpiresAt != 0 || len(f.requests) != 0 {
				t.Fatal("forced drain retained credential", err)
			}
		})
	}
}
func TestHermesUnsafeResumeAlwaysRotatesWithoutReuse(t *testing.T) {
	for _, mode := range []string{"expired", "near-expiry", "empty-generation", "configuring", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			l, w, f, before := warmFixture(t, "stopped")
			switch mode {
			case "expired":
				before.BrokerExpiresAt = time.Now().Add(-time.Second).Unix()
			case "near-expiry":
				before.BrokerExpiresAt = time.Now().Add(time.Second).Unix()
			case "empty-generation":
				before.BrokerGeneration = ""
			case "configuring", "unknown":
				before.State = mode
			}
			if err := l.Store.SaveLease(context.Background(), before); err != nil {
				t.Fatal(err)
			}
			after, err := l.Wake(context.Background(), w)
			if err != nil || len(f.requests) != 1 || f.requests[0].AllowGatewayReuse || f.requests[0].GatewayReuseUntil != 0 || after.BrokerGeneration == before.BrokerGeneration {
				t.Fatal("unsafe preparation reused a credential or process", err)
			}
		})
	}
}
func TestHermesEpochChangeRejectsReuseBeforeRuntime(t *testing.T) {
	l, w, f, _ := warmFixture(t, "stopped")
	l.Deployment = func(context.Context, store.Workspace) (cubesandbox.Deployment, error) {
		return cubesandbox.Deployment{ID: w.DeploymentID, Model: w.Model.Model, InstanceEpoch: "changed"}, nil
	}
	if _, err := l.Wake(context.Background(), w); err == nil || len(f.requests) != 0 {
		t.Fatal("changed epoch reached runtime reuse", err)
	}
	lease, err := l.Store.Lease(context.Background(), w.ID)
	if err != nil || lease.State != "stopped" || lease.BrokerGeneration != "" {
		t.Fatal("model rejection published an active credential", err)
	}
}
func TestHermesCredentialExpiringDuringResumeReconfiguresSameSandboxOnce(t *testing.T) {
	l, w, f, before := warmFixture(t, "stopped")
	now := time.Now()
	l.credentialNow = func() time.Time { return now }
	before.BrokerExpiresAt = now.Add(3 * time.Minute).Unix()
	if err := l.Store.SaveLease(context.Background(), before); err != nil {
		t.Fatal(err)
	}
	f.during = func(q cubesandbox.CreateRequest) {
		if q.AllowGatewayReuse {
			now = now.Add(4 * time.Minute)
		}
	}
	after, err := l.Wake(context.Background(), w)
	if err != nil || len(f.requests) != 2 || !f.requests[0].AllowGatewayReuse || f.requests[1].AllowGatewayReuse || after.BrokerGeneration == before.BrokerGeneration || after.State != "running" {
		t.Fatal("expired preparation was published or not renewed", err)
	}
	if f.requests[0].ExistingSandboxID != f.requests[1].ExistingSandboxID || f.requests[1].ExistingSandboxID != before.SandboxID || f.requests[1].OperationID != before.OperationID {
		t.Fatal("expiry renewal created a replacement resource")
	}
}

func TestHermesWarmConfigurationFailureRetainsIdentityWithoutPublishingRunning(t *testing.T) {
	l, w, f, before := warmFixture(t, "stopped")
	f.createErr = errors.New("owned Gateway readiness failed")
	if _, err := l.Wake(context.Background(), w); err == nil {
		t.Fatal("failed warm configuration was published")
	}
	after, err := l.Store.Lease(context.Background(), w.ID)
	if err != nil || after.State != "configuring" || after.SandboxID != before.SandboxID || after.OperationID != before.OperationID || after.BrokerGeneration != before.BrokerGeneration || after.BrokerExpiresAt != before.BrokerExpiresAt || len(f.requests) != 1 || !f.requests[0].AllowGatewayReuse {
		t.Fatal("warm failure lost identity or activated a lease", err)
	}
}

func TestHermesCredentialExpiryThenDeploymentFailureRetainsRunningSandbox(t *testing.T) {
	l, w, f, before := warmFixture(t, "stopped")
	now := time.Now()
	l.credentialNow = func() time.Time { return now }
	before.BrokerExpiresAt = now.Add(3 * time.Minute).Unix()
	if err := l.Store.SaveLease(context.Background(), before); err != nil {
		t.Fatal(err)
	}
	original := l.Deployment
	callbacks := 0
	l.Deployment = func(ctx context.Context, ws store.Workspace) (cubesandbox.Deployment, error) {
		callbacks++
		if callbacks == 2 {
			return cubesandbox.Deployment{}, errors.New("current model unavailable during renewal")
		}
		return original(ctx, ws)
	}
	f.during = func(q cubesandbox.CreateRequest) {
		if q.AllowGatewayReuse {
			now = now.Add(4 * time.Minute)
		}
	}
	if _, err := l.Wake(context.Background(), w); err == nil {
		t.Fatal("second deployment failure was ignored")
	}
	after, err := l.Store.Lease(context.Background(), w.ID)
	if err != nil || callbacks != 2 || len(f.requests) != 1 || !f.observed.Running || after.State != "configuring" || after.SandboxID != before.SandboxID || after.OperationID != before.OperationID || after.BrokerGeneration != "" || after.BrokerExpiresAt != 0 {
		t.Fatal("renewal failure marked a resumed resource stopped or lost its binding", after.State, err)
	}
}
