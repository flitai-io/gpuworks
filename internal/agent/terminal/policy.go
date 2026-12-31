package terminal

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// TargetAction describes one target change requested via the local control socket.
type TargetAction struct {
	Action      string `json:"action"` // "enable" | "disable"
	DurationSec int64  `json:"duration_sec,omitempty"`
	Forever     bool   `json:"forever,omitempty"`
}

// ControlRequest is sent over the local 0600 Unix socket by `gpuworks-agent web-terminal`.
type ControlRequest struct {
	Op        string        `json:"op"` // "status" | "update"
	Host      *TargetAction `json:"host,omitempty"`
	Container *TargetAction `json:"container,omitempty"`
}

// PolicyStatus is the agent's current effective web-terminal policy snapshot.
type PolicyStatus struct {
	HostEnabled             bool  `json:"host_enabled"`
	HostBase                bool  `json:"host_base"`
	HostTempRemainingSec    int64 `json:"host_temp_remaining_sec"`
	ContainerEnabled        bool  `json:"container_enabled"`
	ContainerBase           bool  `json:"container_base"`
	ContainerTempRemainSec  int64 `json:"container_temp_remaining_sec"`
	ActiveHostSessions      int   `json:"active_host_sessions"`
	ActiveContainerSessions int   `json:"active_container_sessions"`
	Persisted               bool  `json:"persisted,omitempty"`
}

// ControlResponse wraps the control socket reply.
type ControlResponse struct {
	OK     bool         `json:"ok"`
	Error  string       `json:"error,omitempty"`
	Status PolicyStatus `json:"status,omitempty"`
}

// PersistFunc writes permanent baseline changes to gpuworks-agent.conf.
type PersistFunc func(host, container *bool) error

// Policy enforces local node sovereignty over host and container web terminals.
// It owns its own mutex and active-session handles, independent of NodeRuntime.
type Policy struct {
	mu                 sync.Mutex
	now                func() time.Time
	baseHost           bool
	baseContainer      bool
	tempHostUntil      time.Time
	tempContainerUntil time.Time
	hostTimer          *time.Timer
	containerTimer     *time.Timer

	nextID            uint64
	hostSessions      map[uint64]chan string
	containerSessions map[uint64]chan string

	onChange []func()
}

// NewPolicy builds a terminal policy with the given persistent defaults.
func NewPolicy(hostEnabled, containerEnabled bool) *Policy {
	return &Policy{
		now:               time.Now,
		baseHost:          hostEnabled,
		baseContainer:     containerEnabled,
		hostSessions:      map[uint64]chan string{},
		containerSessions: map[uint64]chan string{},
	}
}

// OnChange registers a listener called whenever effective host/container
// allowance changes (including when a temporary countdown expires). Returns an
// unsubscribe function.
func (p *Policy) OnChange(fn func()) func() {
	if p == nil || fn == nil {
		return func() {}
	}
	p.mu.Lock()
	idx := len(p.onChange)
	p.onChange = append(p.onChange, fn)
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		if idx < len(p.onChange) {
			p.onChange[idx] = nil
		}
		p.mu.Unlock()
	}
}

func (p *Policy) notifyChange() {
	p.mu.Lock()
	cbs := make([]func(), 0, len(p.onChange))
	for _, fn := range p.onChange {
		if fn != nil {
			cbs = append(cbs, fn)
		}
	}
	p.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}

func (p *Policy) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// Allows reports whether target ("host" or "container") is currently permitted
// on this node. A nil policy allows everything (legacy default).
func (p *Policy) Allows(target string) bool {
	if p == nil {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.allowsLocked(target, p.clock())
}

func (p *Policy) allowsLocked(target string, now time.Time) bool {
	switch target {
	case proto.TermTargetContainer:
		return p.baseContainer || (!p.tempContainerUntil.IsZero() && now.Before(p.tempContainerUntil))
	default:
		return p.baseHost || (!p.tempHostUntil.IsZero() && now.Before(p.tempHostUntil))
	}
}

// Track registers a live session for target and returns its local cancellation
// channel plus an untrack cleanup function. If target is currently disallowed,
// Track returns ok=false without registering.
func (p *Policy) Track(target string) (cancel <-chan string, untrack func(), ok bool) {
	if p == nil {
		return nil, func() {}, true
	}
	p.mu.Lock()
	if !p.allowsLocked(target, p.clock()) {
		p.mu.Unlock()
		return nil, func() {}, false
	}
	p.nextID++
	id := p.nextID
	ch := make(chan string, 1)
	if target == proto.TermTargetContainer {
		p.containerSessions[id] = ch
	} else {
		p.hostSessions[id] = ch
	}
	p.mu.Unlock()
	return ch, func() {
		p.mu.Lock()
		if target == proto.TermTargetContainer {
			delete(p.containerSessions, id)
		} else {
			delete(p.hostSessions, id)
		}
		p.mu.Unlock()
	}, true
}

// Status returns a snapshot of the current policy and active session counts.
func (p *Policy) Status() PolicyStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.statusLocked(p.clock())
}

func (p *Policy) statusLocked(now time.Time) PolicyStatus {
	var hostRem, contRem int64
	if !p.tempHostUntil.IsZero() && now.Before(p.tempHostUntil) {
		hostRem = int64(p.tempHostUntil.Sub(now).Seconds())
		if hostRem < 1 {
			hostRem = 1
		}
	}
	if !p.tempContainerUntil.IsZero() && now.Before(p.tempContainerUntil) {
		contRem = int64(p.tempContainerUntil.Sub(now).Seconds())
		if contRem < 1 {
			contRem = 1
		}
	}
	return PolicyStatus{
		HostEnabled:             p.allowsLocked(proto.TermTargetHost, now),
		HostBase:                p.baseHost,
		HostTempRemainingSec:    hostRem,
		ContainerEnabled:        p.allowsLocked(proto.TermTargetContainer, now),
		ContainerBase:           p.baseContainer,
		ContainerTempRemainSec:  contRem,
		ActiveHostSessions:      len(p.hostSessions),
		ActiveContainerSessions: len(p.containerSessions),
	}
}

// Apply updates host and/or container policy, optionally persisting permanent
// changes via persist, kicking active sessions whose target became disallowed,
// and firing OnChange listeners if effective allowance changed.
func (p *Policy) Apply(req ControlRequest, persist PersistFunc) (PolicyStatus, error) {
	if req.Host == nil && req.Container == nil {
		return p.Status(), errors.New("at least one of host or container action is required")
	}
	if err := validateTargetAction("host", req.Host); err != nil {
		return PolicyStatus{}, err
	}
	if err := validateTargetAction("container", req.Container); err != nil {
		return PolicyStatus{}, err
	}

	var persistHost, persistContainer *bool
	if req.Host != nil {
		if req.Host.Action == "disable" {
			v := false
			persistHost = &v
		} else if req.Host.Forever {
			v := true
			persistHost = &v
		}
	}
	if req.Container != nil {
		if req.Container.Action == "disable" {
			v := false
			persistContainer = &v
		} else if req.Container.Forever {
			v := true
			persistContainer = &v
		}
	}

	hasDisable := (req.Host != nil && req.Host.Action == "disable") || (req.Container != nil && req.Container.Action == "disable")
	needsPersist := (persistHost != nil || persistContainer != nil) && persist != nil

	// For non-disable permanent changes (--enable-* forever), persist before
	// applying so a disk error does not leave an unpersisted "forever" state.
	// For disable actions, apply and kick active sessions first so a read-only
	// disk or missing config file can never keep terminals open.
	persisted := false
	if needsPersist && !hasDisable {
		if err := persist(persistHost, persistContainer); err != nil {
			return PolicyStatus{}, fmt.Errorf("persist web-terminal policy: %w", err)
		}
		persisted = true
	}

	p.mu.Lock()
	now := p.clock()
	prevHost := p.allowsLocked(proto.TermTargetHost, now)
	prevCont := p.allowsLocked(proto.TermTargetContainer, now)

	var kickHost, kickCont []chan string
	if req.Host != nil {
		kickHost = p.applyTargetLocked(proto.TermTargetHost, *req.Host, now)
	}
	if req.Container != nil {
		kickCont = p.applyTargetLocked(proto.TermTargetContainer, *req.Container, now)
	}

	nextHost := p.allowsLocked(proto.TermTargetHost, now)
	nextCont := p.allowsLocked(proto.TermTargetContainer, now)
	status := p.statusLocked(now)
	status.Persisted = persisted
	p.mu.Unlock()

	for _, ch := range kickHost {
		signalCancel(ch, proto.TermExitDisabledOnNode)
	}
	for _, ch := range kickCont {
		signalCancel(ch, proto.TermExitDisabledOnNode)
	}
	if prevHost != nextHost || prevCont != nextCont {
		p.notifyChange()
	}

	if needsPersist && hasDisable {
		if err := persist(persistHost, persistContainer); err != nil {
			return status, fmt.Errorf("applied in memory, but failed to persist web-terminal policy: %w", err)
		}
		status.Persisted = true
	}
	return status, nil
}

func (p *Policy) applyTargetLocked(target string, act TargetAction, now time.Time) []chan string {
	isCont := target == proto.TermTargetContainer
	stopTimer := func() {
		if isCont {
			if p.containerTimer != nil {
				p.containerTimer.Stop()
				p.containerTimer = nil
			}
		} else {
			if p.hostTimer != nil {
				p.hostTimer.Stop()
				p.hostTimer = nil
			}
		}
	}

	switch act.Action {
	case "disable":
		stopTimer()
		if isCont {
			p.baseContainer = false
			p.tempContainerUntil = time.Time{}
			return drainSessions(p.containerSessions)
		}
		p.baseHost = false
		p.tempHostUntil = time.Time{}
		return drainSessions(p.hostSessions)
	case "enable":
		if act.Forever {
			stopTimer()
			if isCont {
				p.baseContainer = true
				p.tempContainerUntil = time.Time{}
			} else {
				p.baseHost = true
				p.tempHostUntil = time.Time{}
			}
			return nil
		}
		dur := time.Duration(act.DurationSec) * time.Second
		if dur <= 0 {
			dur = time.Second
		}
		until := now.Add(dur)
		stopTimer()
		if isCont {
			p.tempContainerUntil = until
			p.containerTimer = time.AfterFunc(dur, func() { p.expireTemp(proto.TermTargetContainer, until) })
		} else {
			p.tempHostUntil = until
			p.hostTimer = time.AfterFunc(dur, func() { p.expireTemp(proto.TermTargetHost, until) })
		}
		return nil
	}
	return nil
}

// EnableTemporarily is a convenience helper (mainly for tests using sub-second
// durations) that enables target for dur without persisting to disk.
func (p *Policy) EnableTemporarily(target string, dur time.Duration) {
	p.mu.Lock()
	now := p.clock()
	prev := p.allowsLocked(target, now)
	until := now.Add(dur)
	if target == proto.TermTargetContainer {
		if p.containerTimer != nil {
			p.containerTimer.Stop()
		}
		p.tempContainerUntil = until
		p.containerTimer = time.AfterFunc(dur, func() { p.expireTemp(proto.TermTargetContainer, until) })
	} else {
		if p.hostTimer != nil {
			p.hostTimer.Stop()
		}
		p.tempHostUntil = until
		p.hostTimer = time.AfterFunc(dur, func() { p.expireTemp(proto.TermTargetHost, until) })
	}
	next := p.allowsLocked(target, now)
	p.mu.Unlock()
	if prev != next {
		p.notifyChange()
	}
}

func (p *Policy) expireTemp(target string, expectedUntil time.Time) {
	p.mu.Lock()
	var kicked []chan string
	changed := false
	if target == proto.TermTargetContainer {
		if !p.tempContainerUntil.Equal(expectedUntil) {
			p.mu.Unlock()
			return
		}
		p.tempContainerUntil = time.Time{}
		p.containerTimer = nil
		if !p.baseContainer {
			kicked = drainSessions(p.containerSessions)
			changed = true
		}
	} else {
		if !p.tempHostUntil.Equal(expectedUntil) {
			p.mu.Unlock()
			return
		}
		p.tempHostUntil = time.Time{}
		p.hostTimer = nil
		if !p.baseHost {
			kicked = drainSessions(p.hostSessions)
			changed = true
		}
	}
	p.mu.Unlock()

	for _, ch := range kicked {
		signalCancel(ch, proto.TermExitNodeWindowExpired)
	}
	if changed {
		p.notifyChange()
	}
}

// Close stops any active timers when the agent shuts down.
func (p *Policy) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.hostTimer != nil {
		p.hostTimer.Stop()
		p.hostTimer = nil
	}
	if p.containerTimer != nil {
		p.containerTimer.Stop()
		p.containerTimer = nil
	}
	p.mu.Unlock()
}

func validateTargetAction(name string, act *TargetAction) error {
	if act == nil {
		return nil
	}
	switch act.Action {
	case "disable":
		return nil
	case "enable":
		if !act.Forever && act.DurationSec <= 0 {
			return fmt.Errorf("%s enable requires a positive duration or forever", name)
		}
		return nil
	default:
		return fmt.Errorf("invalid %s action %q", name, act.Action)
	}
}

func drainSessions(m map[uint64]chan string) []chan string {
	if len(m) == 0 {
		return nil
	}
	out := make([]chan string, 0, len(m))
	for _, ch := range m {
		out = append(out, ch)
	}
	return out
}

func signalCancel(ch chan string, reason string) {
	select {
	case ch <- reason:
	default:
	}
}
