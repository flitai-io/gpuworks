// Package webterm owns web terminal session policy on the server: the kill
// switch, concurrency limits, idle timeouts and audit records.
//
// It is deliberately separate from the HTTP handler. Admission is where this
// feature's safety lives, and keeping it here means the rules can be tested
// as plain function calls instead of by standing up a server and counting
// status codes. The handler is left with transport concerns only.
//
// The agent has no say in any of this: it does not know who the operator is,
// and it has no access to platform settings. Its only policy input is the
// SIGTERM-to-SIGKILL grace period, which the server passes in the stream header.
package webterm

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// Close reasons recorded in the audit trail.
const (
	ReasonClientClosed = "client_closed"
	ReasonShellExited  = "shell_exited"
	ReasonIdleTimeout  = "idle_timeout"
	ReasonNodeGone     = "node_disconnected"
	ReasonServerError  = "server_error"
	// ReasonInputFailed: the agent ended the session because the shell's
	// pty took no more input (proto.TermExitInputFailed).
	ReasonInputFailed = "input_failed"
	// ReasonPolicyClosed: the platform kill switch was turned off or
	// server.yaml no longer allows the session's target.
	ReasonPolicyClosed = "policy_closed"
	// ReasonAdminDisconnected: an administrator explicitly terminated the
	// active session.
	ReasonAdminDisconnected = "admin_disconnected"
	// ReasonGuardTerminated: the live command risk guard terminated the session
	// after an unmistakable intrusion command or repeated failed challenges.
	ReasonGuardTerminated = "guard_terminated"
)

// Admission failures. Callers map these to status codes; the package does not
// import net/http so it stays testable as pure policy.
var (
	// ErrDisabled means an operator turned the feature off.
	ErrDisabled = errors.New("web terminal is disabled in platform settings")
	// ErrHostDisabled means an operator turned host web terminals off.
	ErrHostDisabled = errors.New("host web terminal is disabled in platform settings")
	// ErrContainerDisabled means an operator turned container web terminals off.
	ErrContainerDisabled = errors.New("container web terminal is disabled in platform settings")
	// ErrSourceNotAllowed means the client's resolved IP is not in allowed_cidrs.
	ErrSourceNotAllowed = errors.New("web terminal access is not allowed from this source address")
	// ErrNodeBusy means this node is at its concurrent session limit.
	ErrNodeBusy = errors.New("too many terminal sessions on this node")
	// ErrClusterBusy means the platform-wide limit is reached.
	ErrClusterBusy = errors.New("too many terminal sessions on this platform")
	// ErrComputeContainerBusy means this compute container is at its limit.
	ErrComputeContainerBusy = errors.New("too many terminal sessions in this container")
)

// maxPerComputeContainer bounds the sessions of one compute container.
const maxPerComputeContainer = 8

// Settings is the operator-configurable web terminal policy read per admission.
type Settings struct {
	Enabled          bool
	HostEnabled      bool
	ContainerEnabled bool
	AllowedCIDRs     []string
	IdleTimeoutMin   int
	GraceSec         int
	MaxPerNode       int
	MaxGlobal        int
}

// DefaultSettings returns the default web terminal policy.
func DefaultSettings() Settings {
	return Settings{
		Enabled:          true,
		HostEnabled:      true,
		ContainerEnabled: true,
		IdleTimeoutMin:   15,
		GraceSec:         6,
		MaxPerNode:       4,
		MaxGlobal:        32,
	}
}

// TargetEnabled reports whether the global switch and target-specific switch
// both allow target ("host" or "container").
func (s Settings) TargetEnabled(target string) bool {
	if !s.Enabled {
		return false
	}
	switch target {
	case "host":
		return s.HostEnabled
	case "container":
		return s.ContainerEnabled
	default:
		return false
	}
}

// AllowsIP reports whether clientAddr is permitted by s.AllowedCIDRs.
func (s Settings) AllowsIP(clientAddr string) bool {
	return CIDRAllowsIP(s.AllowedCIDRs, clientAddr)
}

// Allows reports whether target and clientAddr are both allowed by s.
func (s Settings) Allows(target, clientAddr string) bool {
	return s.TargetEnabled(target) && s.AllowsIP(clientAddr)
}

func (s Settings) checkAdmission(req Request) error {
	if !s.Enabled {
		return ErrDisabled
	}
	addr := req.ClientAddr
	if addr == "" {
		addr = req.ClientIP
	}
	if !s.AllowsIP(addr) {
		return ErrSourceNotAllowed
	}
	switch req.Target {
	case "host":
		if !s.HostEnabled {
			return ErrHostDisabled
		}
	case "container":
		if !s.ContainerEnabled {
			return ErrContainerDisabled
		}
	default:
		return ErrDisabled
	}
	return nil
}

// IdleTimeout returns the idle timeout as a duration.
func (s Settings) IdleTimeout() time.Duration {
	return time.Duration(s.IdleTimeoutMin) * time.Minute
}

// Grace returns the SIGTERM-to-SIGKILL grace period as a duration.
func (s Settings) Grace() time.Duration {
	return time.Duration(s.GraceSec) * time.Second
}

// SessionRecord is the audit record persisted when a session begins.
type SessionRecord struct {
	ID       uint
	UserID   uint
	Username string
	NodeUUID string
	Target   string
	Ref      string
	ClientIP string
}

// Sessions is the slice of the store this package needs. Narrow by design: it
// keeps the fake in tests small and makes the dependency obvious.
type Sessions interface {
	TerminalSettings() Settings
	CreateTerminalSession(*SessionRecord) (*SessionRecord, error)
	CloseTerminalSession(id uint, bytesIn, bytesOut int64, reason string) error
}

// Request describes a session an operator is asking for.
type Request struct {
	UserID   uint
	Username string
	NodeUUID string
	Target   string // store's host | container
	Ref      string // container id when Target is container
	ClientIP string // socket peer IP recorded in terminal_sessions audit rows
	// ClientAddr is the client IP resolved through TrustedProxies, used to
	// enforce terminal.allowed_cidrs at admission and on live policy tightening.
	ClientAddr string
	// ComputeContainer marks a session in the compute container Ref, which its owner
	// works in. The limits per node and platform protect machines from
	// administrators' shells, so it does not count towards them but towards
	// its container's own; and output keeps it open as input does, so that
	// watching a training run is not taken for having left.
	ComputeContainer bool
	// BindSessions optionally binds caller audit state to the session store
	// for this admission.
	BindSessions func(Sessions) Sessions
}

// Manager admits sessions and tracks the live ones.
type Manager struct {
	sessions Sessions
	now      func() time.Time // injectable for tests
	idleOver time.Duration    // see WithIdleTimeout

	guardOnce sync.Once
	guard     *Guard

	mu                  sync.Mutex
	perNode             map[string]int
	perComputeContainer map[string]int
	live                map[uint]*Session
	total               int
}

// Option configures a Manager.
type Option func(*Manager)

// WithIdleTimeout overrides the idle window that platform settings would supply.
//
// Settings express the timeout in whole minutes, which is the right unit for an
// operator but far too coarse for a test to wait on. This is the seam that lets
// idle behaviour be tested in milliseconds; production leaves it unset and the
// configured value applies.
func WithIdleTimeout(d time.Duration) Option {
	return func(m *Manager) { m.idleOver = d }
}

// WithClock replaces the time source used to stamp activity.
func WithClock(now func() time.Time) Option {
	return func(m *Manager) { m.now = now }
}

// WithGuard injects a custom command risk guard (mainly for tests).
func WithGuard(g *Guard) Option {
	return func(m *Manager) { m.guard = g }
}

// Guard returns the manager's live command risk guard, initializing the
// embedded quantized model on first use.
func (m *Manager) Guard() *Guard {
	if m == nil {
		return nil
	}
	m.guardOnce.Do(func() {
		if m.guard == nil {
			m.guard = NewGuard(m.now)
		}
	})
	return m.guard
}

// New returns a Manager backed by s.
func New(s Sessions, opts ...Option) *Manager {
	m := &Manager{sessions: s, now: time.Now, perNode: map[string]int{}, perComputeContainer: map[string]int{}, live: map[uint]*Session{}}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Begin admits a session, writing its audit record.
//
// Limits are checked here rather than on the agent because only the server sees
// the whole cluster. They exist mainly to contain accidents: a UI reconnect loop
// can otherwise exhaust a node's ptys and the agent's goroutines within seconds.
//
// Settings are read per call, so a limit change takes effect immediately.
func (m *Manager) Begin(req Request) (*Session, error) {
	cfg := m.sessions.TerminalSettings()
	if err := cfg.checkAdmission(req); err != nil {
		return nil, err
	}

	// Reserve the slot before the (slower) database write so two concurrent
	// admissions cannot both pass the check.
	release, err := m.reserve(cfg, req)
	if err != nil {
		return nil, err
	}

	sessions := m.sessions
	if req.BindSessions != nil {
		sessions = req.BindSessions(sessions)
	}
	rec, err := sessions.CreateTerminalSession(&SessionRecord{
		UserID:   req.UserID,
		Username: req.Username,
		NodeUUID: req.NodeUUID,
		Target:   req.Target,
		Ref:      req.Ref,
		ClientIP: req.ClientIP,
		// StartedAt is filled in by the store.
	})
	if err != nil {
		release()
		return nil, err
	}

	idle := cfg.IdleTimeout()
	if m.idleOver > 0 {
		idle = m.idleOver
	}
	clientAddr := req.ClientAddr
	if clientAddr == "" {
		clientAddr = req.ClientIP
	}
	s := &Session{
		ID:           rec.ID,
		NodeUUID:     req.NodeUUID,
		Target:       req.Target,
		ClientAddr:   clientAddr,
		Grace:        cfg.Grace(),
		mgr:          m,
		release:      release,
		idle:         idle,
		outputCounts: req.ComputeContainer,
		expired:      make(chan struct{}),
		kicked:       make(chan struct{}),
	}
	m.mu.Lock()
	m.live[s.ID] = s
	m.mu.Unlock()
	s.touch(m.now())
	if s.idle > 0 {
		go s.watchIdle()
	}
	return s, nil
}

// Admits is why Begin would refuse req now, nil when it would not. It takes no
// slot and records nothing.
func (m *Manager) Admits(req Request) error {
	cfg := m.sessions.TerminalSettings()
	if err := cfg.checkAdmission(req); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.full(cfg, req)
}

// full is the limit that leaves req no slot, nil when there is one. The caller
// holds mu.
func (m *Manager) full(cfg Settings, req Request) error {
	switch {
	case req.ComputeContainer && m.perComputeContainer[req.Ref] >= maxPerComputeContainer:
		return ErrComputeContainerBusy
	case req.ComputeContainer:
		return nil
	case m.total >= cfg.MaxGlobal:
		return ErrClusterBusy
	case m.perNode[req.NodeUUID] >= cfg.MaxPerNode:
		return ErrNodeBusy
	}
	return nil
}

// Disconnect terminates one live session by id with reason, reporting whether
// a live session with that id was found.
func (m *Manager) Disconnect(id uint, reason string) bool {
	m.mu.Lock()
	s := m.live[id]
	m.mu.Unlock()
	if s == nil {
		return false
	}
	s.Kick(reason)
	return true
}

// DisconnectAll terminates every live session with reason and returns how many
// sessions were signaled.
func (m *Manager) DisconnectAll(reason string) int {
	return m.DisconnectWhere(func(*Session) bool { return true }, reason)
}

// DisconnectWhere terminates every live session matching match with reason and
// returns how many sessions were signaled.
func (m *Manager) DisconnectWhere(match func(*Session) bool, reason string) int {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.live))
	for _, s := range m.live {
		if match(s) {
			sessions = append(sessions, s)
		}
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.Kick(reason)
	}
	return len(sessions)
}

// reserve takes the slot req needs; release, called once, gives it back.
func (m *Manager) reserve(cfg Settings, req Request) (release func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.full(cfg, req); err != nil {
		return nil, err
	}
	if req.ComputeContainer {
		m.perComputeContainer[req.Ref]++
		return func() { m.giveBack(m.perComputeContainer, req.Ref, 0) }, nil
	}
	m.perNode[req.NodeUUID]++
	m.total++
	return func() { m.giveBack(m.perNode, req.NodeUUID, 1) }, nil
}

func (m *Manager) giveBack(slots map[string]int, key string, ofTotal int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slots[key]--; slots[key] <= 0 {
		delete(slots, key)
	}
	m.total -= ofTotal
}

// Active reports the number of live sessions overall and on one node, those of
// compute containers aside.
func (m *Manager) Active(nodeUUID string) (total, node int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.total, m.perNode[nodeUUID]
}

// Session is one live terminal session.
type Session struct {
	ID         uint
	NodeUUID   string
	Target     string
	ClientAddr string
	// Grace is the SIGTERM-to-SIGKILL window the agent should use; it travels in
	// the stream header so the agent needs no settings of its own.
	Grace time.Duration

	mgr          *Manager
	release      func()
	idle         time.Duration
	outputCounts bool // as activity (Request.ComputeContainer)

	lastActivity atomic.Int64 // unix nanoseconds
	bytesIn      atomic.Int64
	bytesOut     atomic.Int64

	expiredOnce sync.Once
	expired     chan struct{}

	kickOnce   sync.Once
	kicked     chan struct{}
	kickReason atomic.Value

	closeOnce sync.Once
	closeErr  error
}

// Kick requests immediate termination of the live session with reason.
func (s *Session) Kick(reason string) {
	if reason == "" {
		reason = ReasonAdminDisconnected
	}
	s.kickOnce.Do(func() {
		s.kickReason.Store(reason)
		close(s.kicked)
	})
}

// Kicked is closed when the session is forcefully disconnected by policy or an
// administrator.
func (s *Session) Kicked() <-chan struct{} { return s.kicked }

// KickReason returns the reason passed to Kick, or ReasonAdminDisconnected.
func (s *Session) KickReason() string {
	if v, ok := s.kickReason.Load().(string); ok && v != "" {
		return v
	}
	return ReasonAdminDisconnected
}

func (s *Session) touch(t time.Time) { s.lastActivity.Store(t.UnixNano()) }

// Touch records operator input.
//
// Only input counts, except in a compute container (Request.ComputeContainer). Keying the timeout on output instead would let any
// long-running command hold a root shell open forever, and `watch nvidia-smi`
// is exactly the sort of thing people leave running on a GPU node.
func (s *Session) Touch() { s.touch(s.mgr.now()) }

// AddIn counts bytes sent to the pty; AddOut counts bytes received from it.
// Both are called once per frame, so accounting never touches a per-byte path.
func (s *Session) AddIn(n int) { s.bytesIn.Add(int64(n)) }
func (s *Session) AddOut(n int) {
	s.bytesOut.Add(int64(n))
	if s.outputCounts {
		s.Touch()
	}
}

// Bytes returns the transfer totals recorded so far.
func (s *Session) Bytes() (in, out int64) { return s.bytesIn.Load(), s.bytesOut.Load() }

// Expired is closed when the idle timeout fires. The handler selects on it and
// tears the session down with ReasonIdleTimeout.
func (s *Session) Expired() <-chan struct{} { return s.expired }

// watchIdle closes Expired once input has been absent for the idle window.
//
// The check interval is a fraction of the window so a session is never held
// much past its deadline, and is floored so a very short test timeout does not
// spin.
func (s *Session) watchIdle() {
	interval := s.idle / 10
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	if interval > 30*time.Second {
		interval = 30 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-s.expired:
			return
		case now := <-t.C:
			if now.Sub(time.Unix(0, s.lastActivity.Load())) >= s.idle {
				s.expiredOnce.Do(func() { close(s.expired) })
				return
			}
		}
	}
}

// Close finalises the audit record and frees the session's slot. Safe to call
// more than once; only the first call is recorded.
func (s *Session) Close(reason string) error {
	s.closeOnce.Do(func() {
		s.expiredOnce.Do(func() { close(s.expired) }) // stop the idle watchdog
		in, out := s.Bytes()
		s.closeErr = s.mgr.sessions.CloseTerminalSession(s.ID, in, out, reason)
		s.mgr.mu.Lock()
		delete(s.mgr.live, s.ID)
		s.mgr.mu.Unlock()
		s.release()
	})
	return s.closeErr
}
