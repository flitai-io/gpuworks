package appentry

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Workspaces' ports (ADR 0150). An http port is served on an entry port
// like an instance in entry mode port: a one-time ticket traded for the
// entry's own cookie, then the reverse proxy through the hub's tunnel to
// the port's host port on the node's loopback (WebSocket included). A
// workspace's pages are arbitrary user content: they are never served on
// the console's origin. A tcp port is carried by a WebSocket whose binary
// messages are the raw byte stream (ServeWorkspaceTunnel).

// Workspaces resolves workspace ports (apps.Service).
type Workspaces interface {
	// WorkspaceEntryFor assigns (when needed) and returns the entry port of
	// http port name of workspace id within scope ("" any; an instance's
	// ID on the platform API).
	WorkspaceEntryFor(scope, id, name string) (apps.EntryTarget, int, error)
	// WorkspaceTunnelTarget is the node and host port of tcp port name.
	WorkspaceTunnelTarget(scope, id, name string) (nodeUUID string, hostPort int, err error)
	// TouchWorkspace records a use (apps.Activity*).
	TouchWorkspace(id, kind string)
}

// Accounts answers for an account by ID: who it is, false when it is gone.
type Accounts interface {
	AccountUser(id uint) (User, bool)
}

// Bounds of the tunnel.
const (
	// TunnelsPerWorkspace caps the tunnel connections one workspace
	// carries at once.
	TunnelsPerWorkspace = 8
	// TunnelIdleTimeout ends a tunnel connection that carried no byte
	// either way for that long.
	TunnelIdleTimeout = 30 * time.Minute
	// tunnelMessageMax caps one WebSocket message from the client.
	tunnelMessageMax  = 1 << 20
	tunnelOpenTimeout = 15 * time.Second
)

// tunnelIdle holds TunnelIdleTimeout in nanoseconds; tests shorten it while
// tunnels of earlier tests may still read it, hence atomic.
var tunnelIdle atomic.Int64

func init() { tunnelIdle.Store(int64(TunnelIdleTimeout)) }

// grantUser is who a ticket or a cookie acts for: the session's account
// (a console ticket), or the account alone (a platform API ticket), cached
// as session answers are.
func (s *Service) grantUser(sessionHash string, userID uint) (User, bool) {
	if sessionHash != "" {
		return s.sessionUser(sessionHash)
	}
	if s.accounts == nil || userID == 0 {
		return User{}, false
	}
	key := "account:" + strconv.FormatUint(uint64(userID), 10)
	now := s.now()
	s.sessMu.Lock()
	if a, ok := s.sessCache[key]; ok && now.Sub(a.at) < SessionCacheTTL && !now.Before(a.at) {
		s.sessMu.Unlock()
		return a.user, a.valid
	}
	s.sessMu.Unlock()
	user, valid := s.accounts.AccountUser(userID)
	s.sessMu.Lock()
	if len(s.sessCache) >= maxSessionCache {
		s.sessCache = map[string]sessionAnswer{}
	}
	s.sessCache[key] = sessionAnswer{user: user, valid: valid, at: now}
	s.sessMu.Unlock()
	return user, valid
}

func (s *Service) workspacesReady() error {
	if s.workspaces == nil {
		return messages.NewProductError(messages.ErrorWorkspaceNotFound, "workspaces are not served here", nil)
	}
	return nil
}

// WorkspaceTicket is the console's one-time URL opening http port name of
// workspace id, for the session sessionHash of user userID at the console
// origin consoleOrigin.
func (s *Service) WorkspaceTicket(_ context.Context, id, name, consoleOrigin, sessionHash string, userID uint) (dto.AppWorkspacePortOpen, error) {
	if err := s.workspacesReady(); err != nil {
		return dto.AppWorkspacePortOpen{}, err
	}
	target, port, err := s.workspaces.WorkspaceEntryFor("", id, name)
	if err != nil {
		return dto.AppWorkspacePortOpen{}, err
	}
	return s.workspaceTicket(TicketRequest{InstanceID: target.ID, EntryPort: port, ConsoleOrigin: consoleOrigin,
		SessionHash: sessionHash, UserID: userID})
}

// PlatformWorkspaceTicket is the one-time URL an app asks for through the
// platform API, for the account userID it forwarded the identity of: the
// ticket is bound to the account, and the URL to origin (the server's
// address as the workspace's node knows it).
func (s *Service) PlatformWorkspaceTicket(_ context.Context, instanceID, id, name, origin string, userID uint) (dto.AppWorkspacePortOpen, error) {
	if err := s.workspacesReady(); err != nil {
		return dto.AppWorkspacePortOpen{}, err
	}
	target, port, err := s.workspaces.WorkspaceEntryFor(instanceID, id, name)
	if err != nil {
		return dto.AppWorkspacePortOpen{}, err
	}
	return s.workspaceTicket(TicketRequest{InstanceID: target.ID, EntryPort: port, ConsoleOrigin: origin, UserID: userID, AccountOnly: true})
}

func (s *Service) workspaceTicket(req TicketRequest) (dto.AppWorkspacePortOpen, error) {
	url, err := s.IssueTicket(req)
	switch {
	case errors.Is(err, ErrNotConfigured):
		return dto.AppWorkspacePortOpen{}, messages.WrapProductError(messages.ErrorAppEntryNotConfigured,
			"the server has no app entry ports (apps_listen in server.yaml)", nil, err)
	case errors.Is(err, ErrTicketsFull):
		return dto.AppWorkspacePortOpen{}, messages.WrapProductError(messages.ErrorAppEntryBusy,
			"too many app tickets are waiting to be used; retry shortly", nil, err)
	case err != nil:
		return dto.AppWorkspacePortOpen{}, err
	}
	return dto.AppWorkspacePortOpen{URL: url, EntryPort: req.EntryPort}, nil
}

// tunnelSlots counts the tunnel connections of each workspace.
type tunnelSlots struct {
	mu    sync.Mutex
	count map[string]int
}

func (t *tunnelSlots) take(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.count == nil {
		t.count = map[string]int{}
	}
	if t.count[id] >= TunnelsPerWorkspace {
		return false
	}
	t.count[id]++
	return true
}

func (t *tunnelSlots) give(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.count[id] <= 1 {
		delete(t.count, id)
		return
	}
	t.count[id]--
}

// WorkspaceTunnelError is a refusal of a tunnel before the upgrade: the
// caller answers it with its own error writer.
type WorkspaceTunnelError struct{ Err error }

func (e *WorkspaceTunnelError) Error() string { return e.Err.Error() }
func (e *WorkspaceTunnelError) Unwrap() error { return e.Err }

// ServeWorkspaceTunnel carries tcp port name of workspace id (within
// scope) over a WebSocket: every binary message from the client is bytes to
// the port, every byte from the port goes back as a binary message. The
// caller has authenticated the request (an administrator, or an instance's
// platform token); who names it in the audit line. A refusal before the
// upgrade is returned (the port's, WORKSPACE_TUNNEL_LIMIT, the tunnel's
// failure to open) for the caller to answer; after it the connection just
// ends. A connection that carries nothing either way for TunnelIdleTimeout
// is closed.
func (s *Service) ServeWorkspaceTunnel(w http.ResponseWriter, r *http.Request, scope, id, name, who string) error {
	if err := s.workspacesReady(); err != nil {
		return err
	}
	nodeUUID, hostPort, err := s.workspaces.WorkspaceTunnelTarget(scope, id, name)
	if err != nil {
		return err
	}
	if !s.tunnels.take(id) {
		return messages.NewProductError(messages.ErrorWorkspaceTunnelLimit,
			"workspace "+id+" already carries "+strconv.Itoa(TunnelsPerWorkspace)+" tunnel connections",
			map[string]any{"id": id, "limit": TunnelsPerWorkspace})
	}
	defer s.tunnels.give(id)
	openCtx, cancel := context.WithTimeout(r.Context(), tunnelOpenTimeout)
	upstream, err := s.tunneler.OpenTunnel(openCtx, nodeUUID, net.JoinHostPort("127.0.0.1", strconv.Itoa(hostPort)))
	cancel()
	if err != nil {
		return messages.WrapProductError(messages.ErrorWorkspaceNodeOffline, "the tunnel to workspace "+id+" could not be opened",
			map[string]any{"id": id, "node": nodeUUID}, err)
	}
	defer upstream.Close()
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
	if err != nil {
		s.log.Warn("workspace tunnel upgrade failed", "workspace", id, "port", name, "err", err)
		return nil
	}
	c.SetReadLimit(tunnelMessageMax)
	s.workspaces.TouchWorkspace(id, apps.ActivityTunnel)
	started := s.now()
	in, out, reason := s.bridgeTunnel(r.Context(), c, upstream, func() { s.workspaces.TouchWorkspace(id, apps.ActivityTunnel) })
	_ = c.Close(websocket.StatusNormalClosure, reason)
	s.log.Info("workspace tunnel", "workspace", id, "port", name, "by", who, "bytes_in", in, "bytes_out", out,
		"duration_ms", s.now().Sub(started).Milliseconds(), "end", reason)
	return nil
}

// bridgeTunnel copies bytes both ways until one side ends or the
// connection idles out, and returns the bytes each way and why it ended.
func (s *Service) bridgeTunnel(ctx context.Context, c *websocket.Conn, upstream net.Conn, touched func()) (int64, int64, string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client := websocket.NetConn(ctx, c, websocket.MessageBinary)
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	activity := func() { last.Store(time.Now().UnixNano()) }
	var in, out atomic.Int64
	done := make(chan string, 2)
	go func() {
		_, _ = io.Copy(upstream, &countingReader{r: client, n: &in, seen: activity})
		_ = upstream.Close()
		done <- "client"
	}()
	go func() {
		_, _ = io.Copy(client, &countingReader{r: upstream, n: &out, seen: activity})
		_ = client.Close()
		done <- "workspace"
	}()
	idle := time.Duration(tunnelIdle.Load())
	tick := time.NewTicker(min(idle/4, time.Minute))
	defer tick.Stop()
	reason, prevTick := "", time.Now()
	for reason == "" {
		select {
		case end := <-done:
			reason = end
		case <-ctx.Done():
			reason = "canceled"
		case now := <-tick.C:
			seen := time.Unix(0, last.Load())
			if now.Sub(seen) >= idle {
				reason = "idle"
			} else {
				if seen.After(prevTick) {
					touched()
				}
				prevTick = now
			}
		}
	}
	_ = upstream.Close()
	_ = client.Close()
	return in.Load(), out.Load(), reason
}

// countingReader counts the bytes read through it and notes each read.
type countingReader struct {
	r    io.Reader
	n    *atomic.Int64
	seen func()
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.n.Add(int64(n))
		c.seen()
	}
	return n, err
}
