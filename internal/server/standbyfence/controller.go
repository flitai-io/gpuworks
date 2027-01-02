package standbyfence

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/leaderterm"
	"gpuworks.ai/gpuworks/internal/server/replicated"
)

// unfencedWorkers is the explicit allowlist of infrastructure loops that MUST
// continue running while a shadow cluster is in fenced standby mode so Raft
// quorum, replicated settings follow, tenant state reads, local self-logs,
// observability replication, and cluster admission cleanup stay healthy.
//
// Every other worker (including future workers and extension services) is
// fenced fail-closed by default until ActivateStandby clears the fence.
var unfencedWorkers = map[string]bool{
	"database_steps":             true,
	"cluster_admission_release":  true,
	"replicated_settings_follow": true,
	"replicated_settings_seed":   true,
	"tenant_states":              true,
	"self_logs":                  true,
	"obs_replication":            true,
}

// Controller tracks the replicated standby-fence and maintenance write-freeze
// switches for a running server process.
type Controller struct {
	standby *replicated.Setting[dto.StandbyFenceStatus]
	freeze  *replicated.Setting[dto.WriteFreezeStatus]
	log     *slog.Logger
	now     func() time.Time

	fenced atomic.Bool
	frozen atomic.Bool

	mu         sync.Mutex
	activeCh   chan struct{}
	onActivate func()
}

// SetOnActivate registers a callback invoked whenever standby fencing lifts
// (fenced transitions from true to false) so the server can reset session
// reconnect observation windows without restarting.
func (c *Controller) SetOnActivate(fn func()) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.onActivate = fn
	c.mu.Unlock()
}

// New registers the standby-fence and write-freeze replicated settings in
// group, reads their initial state synchronously from rows before any worker
// or HTTP handler runs, and wires live OnChange transitions.
func New(group *replicated.Group, rows replicated.Rows, standbyKey, freezeKey string, log *slog.Logger) (*Controller, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Controller{
		log:      log.With("component", "standby_fence"),
		now:      time.Now,
		activeCh: make(chan struct{}),
	}
	standby, err := replicated.New(group, rows, replicated.Spec[dto.StandbyFenceStatus]{
		Key:   standbyKey,
		Codec: standbyCodec,
	})
	if err != nil {
		return nil, err
	}
	if _, ok := standby.Confirmed(); !ok {
		return nil, fmt.Errorf("standby_fence setting is malformed; refusing to boot unfenced")
	}
	freeze, err := replicated.New(group, rows, replicated.Spec[dto.WriteFreezeStatus]{
		Key:   freezeKey,
		Codec: freezeCodec,
	})
	if err != nil {
		return nil, err
	}
	if _, ok := freeze.Confirmed(); !ok {
		return nil, fmt.Errorf("write_freeze setting is malformed; refusing to boot unfrozen")
	}
	c.standby = standby
	c.freeze = freeze
	c.applyStandby(standby.Get())
	c.applyFreeze(freeze.Get())
	standby.OnChange(c.applyStandby)
	freeze.OnChange(c.applyFreeze)
	return c, nil
}

func (c *Controller) applyStandby(s dto.StandbyFenceStatus) {
	c.mu.Lock()
	wasFenced := c.fenced.Load()
	if !s.Fenced {
		var onActivate func()
		if wasFenced {
			onActivate = c.onActivate
		}
		c.mu.Unlock()
		if onActivate != nil {
			onActivate()
		}
		c.mu.Lock()
		prev := c.fenced.Swap(false)
		select {
		case <-c.activeCh:
		default:
			close(c.activeCh)
		}
		if prev {
			c.log.Info("standby fence lifted; active control loops unblocked", "by", s.UpdatedBy)
		}
		c.mu.Unlock()
		return
	}
	prev := c.fenced.Swap(true)
	// Transitioned back to fenced (or initialized fenced): ensure activeCh is open.
	select {
	case <-c.activeCh:
		c.activeCh = make(chan struct{})
	default:
	}
	if !prev {
		c.log.Info("standby fence active; outbound and mutating control loops held", "reason", s.Reason)
	}
	c.mu.Unlock()
}

func (c *Controller) applyFreeze(s dto.WriteFreezeStatus) {
	prev := c.frozen.Swap(s.Frozen)
	if prev != s.Frozen {
		c.log.Info("maintenance write freeze changed", "frozen", s.Frozen, "reason", s.Reason, "by", s.UpdatedBy)
	}
}

// Fenced reports whether the cluster is currently in fenced standby mode.
func (c *Controller) Fenced() bool {
	return c != nil && c.fenced.Load()
}

// Frozen reports whether control-plane writes are currently frozen.
func (c *Controller) Frozen() bool {
	return c != nil && c.frozen.Load()
}

// StandbyStatus returns the current replicated standby-fence record.
func (c *Controller) StandbyStatus() dto.StandbyFenceStatus {
	if c == nil || c.standby == nil {
		return dto.StandbyFenceStatus{}
	}
	return c.standby.Get()
}

// WriteFreezeStatus returns the current replicated write-freeze record.
func (c *Controller) WriteFreezeStatus() dto.WriteFreezeStatus {
	if c == nil || c.freeze == nil {
		return dto.WriteFreezeStatus{}
	}
	return c.freeze.Get()
}

// WaitActive blocks while the cluster is in fenced standby mode, returning nil
// immediately once unfenced or ctx.Err() when ctx ends.
func (c *Controller) WaitActive(ctx context.Context) error {
	if c == nil {
		return nil
	}
	for {
		c.mu.Lock()
		if !c.fenced.Load() {
			c.mu.Unlock()
			return nil
		}
		ch := c.activeCh
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Gate wraps a background worker function so it waits until standby fencing is
// cleared before executing a single tick.
func (c *Controller) Gate(fn func(context.Context)) func(context.Context) {
	if c == nil || fn == nil {
		return fn
	}
	return func(ctx context.Context) {
		if err := c.WaitActive(ctx); err != nil {
			return
		}
		fn(ctx)
	}
}

// GateWorkers returns a copy of workers with every non-infrastructure worker
// gated fail-closed behind WaitActive.
func (c *Controller) GateWorkers(workers []leaderterm.Worker) []leaderterm.Worker {
	if c == nil {
		return workers
	}
	out := make([]leaderterm.Worker, len(workers))
	for i, w := range workers {
		if !unfencedWorkers[w.Name] {
			w.Run = c.Gate(w.Run)
		}
		out[i] = w
	}
	return out
}

// ActivateStandby clears the standby fence atomically through write (recording
// the audit event in the same transaction) and immediately unblocks gated
// workers in this process; peer members follow via replicated_settings_follow.
// Calling ActivateStandby when already active is a no-op that preserves the
// original record without writing or recording a mutation audit.
func (c *Controller) ActivateStandby(ctx context.Context, by string, write func(ctx context.Context, key, raw string, committed func()) error) (dto.StandbyFenceStatus, error) {
	if err := c.standby.Refresh(); err != nil {
		return dto.StandbyFenceStatus{}, err
	}
	cur := c.StandbyStatus()
	if !cur.Fenced {
		return cur, nil
	}
	next := dto.StandbyFenceStatus{
		Fenced:    false,
		UpdatedAt: c.now().UTC().Format(time.RFC3339),
		UpdatedBy: strings.TrimSpace(by),
	}
	if err := c.saveStandby(ctx, next, write); err != nil {
		return dto.StandbyFenceStatus{}, err
	}
	return next, nil
}

// SetWriteFreeze toggles maintenance write-freeze atomically through write.
// Calling SetWriteFreeze with the same state and reason is a no-op that
// preserves the original record without writing or recording a mutation audit.
func (c *Controller) SetWriteFreeze(ctx context.Context, frozen bool, reason, by string, write func(ctx context.Context, key, raw string, committed func()) error) (dto.WriteFreezeStatus, error) {
	reason = strings.TrimSpace(reason)
	if err := c.freeze.Refresh(); err != nil {
		return dto.WriteFreezeStatus{}, err
	}
	cur := c.WriteFreezeStatus()
	if cur.Frozen == frozen && cur.Reason == reason {
		return cur, nil
	}
	next := dto.WriteFreezeStatus{
		Frozen:    frozen,
		Reason:    reason,
		UpdatedAt: c.now().UTC().Format(time.RFC3339),
		UpdatedBy: strings.TrimSpace(by),
	}
	if err := c.saveFreeze(ctx, next, write); err != nil {
		return dto.WriteFreezeStatus{}, err
	}
	return next, nil
}

func (c *Controller) saveStandby(ctx context.Context, v dto.StandbyFenceStatus, write func(ctx context.Context, key, raw string, committed func()) error) error {
	if write != nil {
		return c.standby.SaveThrough(ctx, v, write)
	}
	return c.standby.Save(ctx, v)
}

func (c *Controller) saveFreeze(ctx context.Context, v dto.WriteFreezeStatus, write func(ctx context.Context, key, raw string, committed func()) error) error {
	if write != nil {
		return c.freeze.SaveThrough(ctx, v, write)
	}
	return c.freeze.Save(ctx, v)
}
