// Package app coordinates durable workspaces with disposable runtime leases.
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/storagekind"
	"gpuworks.ai/cloud-agent/internal/store"
	"sync"
	"sync/atomic"
	"time"
)

type keyedLock struct {
	mu     sync.Mutex
	active int
}

var ErrDraining = errors.New("plugin is draining; retry later")
var ErrCapacity = errors.New("execution node capacity is occupied; retry after idle resources are saved")

type Lifecycle struct {
	Store            *store.Store
	Runtime          cubesandbox.Provider
	Capacity         int
	createMu         sync.Mutex
	TemplateID       string
	HermesTemplateID string
	Deployment       func(context.Context, store.Workspace) (cubesandbox.Deployment, error)
	Idle             time.Duration
	mu               sync.Mutex
	locks            map[string]*keyedLock
	draining         atomic.Bool
	credentialNow    func() time.Time
	policyMu         sync.RWMutex
	operationMu      sync.RWMutex
}

func (l *Lifecycle) lock(id string) *keyedLock {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.locks == nil {
		l.locks = map[string]*keyedLock{}
	}
	k := l.locks[id]
	if k == nil {
		k = &keyedLock{}
		l.locks[id] = k
	}
	return k
}
func (l *Lifecycle) Wake(ctx context.Context, w store.Workspace) (store.Lease, error) {
	l.operationMu.RLock()
	defer l.operationMu.RUnlock()
	k := l.lock(w.ID)
	k.mu.Lock()
	defer k.mu.Unlock()
	return l.wake(ctx, w)
}
func (l *Lifecycle) wake(ctx context.Context, w store.Workspace) (store.Lease, error) {
	if err := ctx.Err(); err != nil {
		return store.Lease{}, err
	}
	if l.draining.Load() {
		return store.Lease{}, ErrDraining
	}
	storage, err := storagekind.Normalize(w.AgentKind, w.StorageKind)
	if err != nil {
		return store.Lease{}, err
	}
	w.StorageKind = storage
	lease, e := l.Store.Lease(ctx, w.ID)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return lease, e
	}
	// A persisted empty-ID starting intent may have reached the runtime before
	// a process crash. Only reconciliation can recover it; absence is not proof.
	if lease.State == "starting" && lease.SandboxID == "" {
		lease.State = "unknown"
		if err := l.Store.SaveLease(ctx, lease); err != nil {
			return lease, err
		}
	}
	if lease.State == "unknown" {
		observed, err := l.Runtime.Reconcile(ctx, cubesandbox.Scope{WorkspaceID: w.ID, OwnerID: w.UserID}, lease.OperationID)
		if err != nil {
			return lease, err
		}
		if !observed.Known {
			return lease, errors.New("create outcome still unknown; operation retained without retrying create")
		}
		if err = cubesandbox.ValidateStorageBinding(observed, w.AgentKind, w.StorageKind); err != nil {
			return lease, err
		}
		if observed.ID == "" || (lease.SandboxID != "" && lease.SandboxID != observed.ID) {
			return lease, errors.New("reconciled sandbox identity mismatch; lease retained")
		}
		lease.SandboxID = observed.ID
		lease.State = "configuring"
		if err = l.Store.SaveLease(ctx, lease); err != nil {
			return lease, err
		}
	}
	boundForReuse := false
	if lease.SandboxID != "" && (lease.State != "stopped" || storage == storagekind.RootfsPause) {
		o, e := l.Runtime.Observe(ctx, cubesandbox.Scope{WorkspaceID: w.ID, OwnerID: w.UserID}, lease.SandboxID)
		if e != nil {
			return lease, e
		}
		if !o.Known {
			return lease, errors.New("sandbox state unknown; lease retained")
		}
		if e = cubesandbox.ValidateStorageBinding(o, w.AgentKind, w.StorageKind); e != nil {
			return lease, e
		}
		if storage == storagekind.RootfsPause && (o.ID != lease.SandboxID || o.OperationID != lease.OperationID) {
			return lease, errors.New("rootfs sandbox operation identity mismatch; lease retained")
		}
		boundForReuse = o.ID == lease.SandboxID && o.OperationID == lease.OperationID && o.OwnerID == w.UserID && o.WorkspaceID == w.ID
		if o.Running && lease.State == "running" && lease.BrokerExpiresAt > l.credentialTime().Unix() {
			lease.LastActive = time.Now().Unix()
			return lease, l.Store.SaveLease(ctx, lease)
		}
	}
	activeTasks, taskErr := l.Store.ExecutingTasks(ctx, w.ID)
	if taskErr != nil {
		return lease, taskErr
	}
	if lease.SandboxID != "" && (l.lock(w.ID).active > 0 || activeTasks) {
		return lease, errors.New("sandbox reconfiguration deferred while active or unresolved tasks exist")
	}
	// Persist intent before Create. Unknown create outcomes are reconciled by
	// operation identity and never retried while absence remains uncertain.
	template := l.TemplateID
	if w.AgentKind == "hermes" {
		template = l.HermesTemplateID
	}
	if w.AgentKind != "" && w.AgentKind != "hermes" && w.AgentKind != "openclaw" {
		return lease, errors.New("unsupported Agent runtime")
	}
	if template == "" {
		return lease, errors.New("selected Agent runtime template is not configured")
	}
	l.createMu.Lock()
	defer l.createMu.Unlock()
	_, capacity := l.Policy()
	if capacity > 0 {
		if err := l.capacityFor(ctx, w.ID, capacity); err != nil {
			return lease, err
		}
	}
	if lease.OperationID == "" {
		lease = store.Lease{WorkspaceID: w.ID, OperationID: auth.ID(), State: "starting", LastActive: time.Now().Unix()}
		if e = l.Store.SaveLease(ctx, lease); e != nil {
			return lease, e
		}
	}
	previousState := lease.State
	// Keep the original deadline, never turn repeated idle cycles into an
	// indefinitely valid credential. Near-expiry resumes take the cold path.
	allowReuse := w.AgentKind == "hermes" && storage == storagekind.RootfsPause && previousState == "stopped" && boundForReuse && lease.SandboxID != "" && lease.OperationID != "" && w.Model.InstanceEpoch != "" && lease.BrokerGeneration != "" && lease.BrokerExpiresAt > l.credentialTime().Add(2*time.Minute).Unix()
	if !allowReuse {
		lease.BrokerGeneration = auth.ID()
		lease.BrokerExpiresAt = l.credentialTime().Add(24 * time.Hour).Unix()
	}
	lease.State = "starting"
	if e = l.Store.SaveLease(ctx, lease); e != nil {
		return lease, e
	}
	sandbox, e := l.prepareRuntime(ctx, w, lease, allowReuse)
	// Once preparation succeeded the VM may be running, even if a subsequent
	// credential renewal cannot resolve its model. Never roll it back to stopped.
	runtimePrepared := e == nil
	// No Agent has been dispatched. If a paused credential expired while the
	// runtime resumed, renew and configure this same sandbox once before publish.
	if e == nil && allowReuse && lease.BrokerExpiresAt <= l.credentialTime().Unix() {
		lease.BrokerGeneration = auth.ID()
		lease.BrokerExpiresAt = l.credentialTime().Add(24 * time.Hour).Unix()
		if err := l.Store.SaveLease(ctx, lease); err != nil {
			return lease, err
		}
		sandbox, e = l.prepareRuntime(ctx, w, lease, false)
	}

	if e != nil {
		var setup *deploymentPreparationError
		if errors.As(e, &setup) {
			lease.State = previousState
			if runtimePrepared {
				lease.State = "configuring"
			} else if lease.SandboxID == "" {
				lease.State = "stopped"
			}
			lease.BrokerGeneration = ""
			lease.BrokerExpiresAt = 0
			return lease, errors.Join(setup.err, l.Store.SaveLease(context.WithoutCancel(ctx), lease))
		}
		lease.Error = e.Error()
		if sandbox.ID != "" {
			lease.SandboxID = sandbox.ID
			lease.State = "configuring"
		}
		var rejected *cubesandbox.NotCreatedError
		var unknown *cubesandbox.UnknownOutcomeError
		if sandbox.ID == "" && lease.SandboxID == "" && errors.As(e, &rejected) {
			lease.State = "stopped"
			lease.BrokerGeneration = ""
			lease.BrokerExpiresAt = 0
		} else if errors.As(e, &unknown) || (sandbox.ID == "" && lease.SandboxID == "") {
			lease.State = "unknown"
		} else {
			lease.State = "configuring"
		}
		saveErr := l.Store.SaveLease(context.WithoutCancel(ctx), lease)
		return lease, errors.Join(e, saveErr)
	}
	if err := cubesandbox.ValidateStorageBinding(sandbox, w.AgentKind, w.StorageKind); err != nil {
		lease.SandboxID = sandbox.ID
		lease.State = "configuring"
		lease.Error = err.Error()
		return lease, errors.Join(err, l.Store.SaveLease(context.WithoutCancel(ctx), lease))
	}
	lease.SandboxID = sandbox.ID
	lease.State = "running"
	lease.Error = ""
	lease.LastActive = time.Now().Unix()
	return lease, l.Store.SaveLease(ctx, lease)
}

// Activity spans the actual task, including streams and tool work, not merely
// an HTTP request. Its release is idempotent and updates the idle deadline.
func (l *Lifecycle) Activity(ctx context.Context, w store.Workspace) (store.Lease, func(), error) {
	l.operationMu.RLock()
	defer l.operationMu.RUnlock()
	k := l.lock(w.ID)
	k.mu.Lock()
	lease, e := l.wake(ctx, w)
	if e == nil {
		k.active++
	}
	k.mu.Unlock()
	if e != nil {
		return lease, nil, e
	}
	var once sync.Once
	return lease, func() {
		once.Do(func() {
			k.mu.Lock()
			defer k.mu.Unlock()
			k.active--
			lease, e := l.Store.Lease(context.Background(), w.ID)
			if e == nil {
				lease.LastActive = time.Now().Unix()
				_ = l.Store.SaveLease(context.Background(), lease)
			}
		})
	}, nil
}
func (l *Lifecycle) Reap(ctx context.Context) error {
	leases, e := l.Store.Leases(ctx)
	if e != nil {
		return e
	}
	var failures []error
	for _, lease := range leases {
		if e = l.reapOne(ctx, lease.WorkspaceID, false); e != nil {
			failures = append(failures, e)
		}
	}
	return errors.Join(failures...)
}
func (l *Lifecycle) reapOne(ctx context.Context, id string, force bool) error {
	k := l.lock(id)
	k.mu.Lock()
	defer k.mu.Unlock()
	return l.reapLocked(ctx, id, k, force, false)
}

func (l *Lifecycle) reapLocked(ctx context.Context, id string, k *keyedLock, force, pressure bool) error {
	lease, e := l.Store.Lease(ctx, id)
	if e != nil {
		return e
	}
	if force && (lease.State == "unknown" || lease.State == "starting" || lease.State == "configuring") {
		return errors.New("unresolved sandbox operation; drain refused")
	}
	active, e := l.Store.ActiveTasks(ctx, id)
	if e != nil {
		return e
	}
	if force && (active || k.active > 0) {
		return errors.New("task still active; drain refused")
	}
	if force && lease.State == "stopped" {
		if lease.BrokerGeneration == "" && lease.BrokerExpiresAt == 0 {
			return nil
		}
		lease.BrokerGeneration = ""
		lease.BrokerExpiresAt = 0
		return l.Store.SaveLease(ctx, lease)
	}
	if active || k.active > 0 || lease.State != "running" || (!force && !pressure && time.Since(time.Unix(lease.LastActive, 0)) < l.IdleDuration()) {
		return nil
	}
	w, e := l.Store.WorkspaceByID(ctx, id)
	if e != nil {
		return e
	}
	scope := cubesandbox.Scope{WorkspaceID: w.ID, OwnerID: w.UserID}
	o, e := l.Runtime.Observe(ctx, scope, lease.SandboxID)
	if e != nil {
		return e
	}
	if !o.Known {
		return fmt.Errorf("%s: state unknown; retaining lease", id)
	}
	if e = cubesandbox.ValidateStorageBinding(o, w.AgentKind, w.StorageKind); e != nil {
		return e
	}
	if o.TaskActive {
		if force {
			return errors.New("runtime has active task; drain refused")
		}
		return nil
	}
	if !o.Running && o.State != "paused" {
		return errors.New("sandbox is neither running nor confirmed paused; lease retained")
	}
	saved, e := l.Runtime.Persist(ctx, scope, lease.SandboxID)
	if e != nil {
		return fmt.Errorf("%s: save failed; retaining runtime: %w", id, e)
	}
	if !saved.Confirmed {
		return errors.New("snapshot not confirmed; retaining runtime")
	}
	if e = l.Runtime.Stop(ctx, scope, lease.SandboxID, saved); e != nil {
		return e
	}
	lease.State = "stopped"
	// Ordinary Hermes rootfs pauses revoke admission through state. Forced drain
	// is permanent credential revocation; OpenClaw retains its existing policy.
	if force || w.AgentKind != "hermes" || w.StorageKind != storagekind.RootfsPause {
		lease.BrokerGeneration = ""
		lease.BrokerExpiresAt = 0
	}
	return l.Store.SaveLease(ctx, lease)
}

func (l *Lifecycle) Drain(ctx context.Context) error {
	if !l.draining.CompareAndSwap(false, true) {
		return errors.New("drain already in progress")
	}
	l.operationMu.Lock()
	defer l.operationMu.Unlock()
	if e := ctx.Err(); e != nil {
		l.draining.Store(false)
		return e
	}
	leases, e := l.Store.Leases(ctx)
	if e != nil {
		l.draining.Store(false)
		return e
	}
	var failures []error
	for _, lease := range leases {
		if e = l.reapOne(ctx, lease.WorkspaceID, true); e != nil {
			failures = append(failures, e)
		}
	}
	e = errors.Join(failures...)
	if e != nil {
		l.draining.Store(false)
	}
	return e
}

// SetPolicy changes future admission and idle deadlines without replacing
// workspace locks, task activity counters, or any live runtime lease.
func (l *Lifecycle) SetPolicy(idle time.Duration, capacity int) {
	l.policyMu.Lock()
	defer l.policyMu.Unlock()
	l.Idle = idle
	l.Capacity = capacity
}
func (l *Lifecycle) Policy() (time.Duration, int) {
	l.policyMu.RLock()
	defer l.policyMu.RUnlock()
	return l.Idle, l.Capacity
}
func (l *Lifecycle) IdleDuration() time.Duration { idle, _ := l.Policy(); return idle }

func (l *Lifecycle) ResumeAfterRejectedConfiguration() { l.draining.Store(false) }

func (l *Lifecycle) IsDraining() bool { return l.draining.Load() }
