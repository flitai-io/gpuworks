// Package appentry serves the web interfaces of app instances (ADR 0141),
// two ways, by the app's entry mode (apps.EntryMode):
//
//   - path: below the console's own origin at /app/<instance name>/, for a
//     signed-in administrator, with every platform credential kept from the
//     app (ServePath);
//   - port: on an entry port of its own (apps_listen), each port one
//     instance's origin, opened by a one-time ticket the console asks for
//     and traded for a cookie of the entry's own (Ticket, Handler, Serve).
//
// Either way the request reaches the instance's web port on its node through
// the hub's tunnel, with a signed X-GPUWorks-Identity header saying who is
// asking (identity.go).
//
// It depends only on the interfaces below: the instance records, the node
// tunnel and the management sessions are someone else's.
package appentry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// Instances finds an instance for its entry. EntryByName and EntryByPort are
// on every request's path: answered from memory once warm (apps.Service).
type Instances interface {
	EntryByName(name string) (apps.EntryTarget, bool)
	EntryByPort(port int) (apps.EntryTarget, bool)
	// EntryPortFor is the entry port of an instance in entry mode port,
	// assigned when it has none; refusals are product errors.
	EntryPortFor(id string) (apps.EntryTarget, int, error)
}

// Tunneler opens a stream to an address on a node (hub.OpenTunnel).
type Tunneler interface {
	OpenTunnel(ctx context.Context, nodeUUID, dst string) (net.Conn, error)
}

// User is who a request acts for: the signed-in account.
type User struct {
	ID       uint
	Username string
	Role     string
}

// admin reports whether the account may open apps: platform administrators
// only in this version, as for the app APIs. The adapters give an account
// the administrator's role only when it is one (app.appEntryRole); the role
// ceiling answers for it.
func (u User) admin() bool { return auth.PlatformAdministrator(u.Role, true) }

// Sessions answers for a management session by its hash: the account it is
// signed in as, false when it is gone or expired. The entry caches answers
// for SessionCacheTTL.
type Sessions interface {
	SessionUser(sessionHash string) (User, bool)
}

// TicketRequest is what a ticket binds.
type TicketRequest struct {
	InstanceID    string
	EntryPort     int
	ConsoleOrigin string // the management request origin that passed the Origin check, e.g. https://host:8800
	SessionHash   string
	UserID        uint
	// AccountOnly binds the ticket to the account alone (no session): a
	// ticket the platform API issues for a workspace port, for the account
	// an app forwarded the identity of. Its cookie is then good while the
	// account exists and is an administrator (Options.Accounts).
	AccountOnly bool
}

// Errors IssueTicket returns.
var (
	// ErrNotConfigured: apps_listen opens no port.
	ErrNotConfigured = errors.New("the app entry has no ports")
	// ErrTicketsFull: too many outstanding tickets; fails closed.
	ErrTicketsFull = errors.New("too many outstanding app tickets")
)

const (
	// TicketTTL is how long a ticket can be redeemed.
	TicketTTL = 60 * time.Second
	// MaxTickets bounds outstanding tickets.
	MaxTickets = 4096
	// SessionCacheTTL is how long a session answer is reused.
	SessionCacheTTL = 10 * time.Second
	maxSessionCache = 4096

	// TicketParam is the query parameter carrying a ticket.
	TicketParam = "gpuworks_ticket"
	// CookiePrefix is what every platform cookie's name starts with. The
	// entry strips such cookies from requests and drops them from responses.
	CookiePrefix = "gpuworks_"
	// cookieNamePrefix + instance ID is the entry cookie.
	cookieNamePrefix = "gpuworks_app_"
)

// Options builds a Service.
type Options struct {
	Instances Instances
	Tunneler  Tunneler
	Sessions  Sessions
	// Ports are the entry ports apps_listen opens; empty means there is no
	// port entry.
	Ports []int
	// Key signs entry cookies. Derive it from a server secret so cookies
	// survive restarts; at least 32 bytes.
	Key []byte
	// Identity derives each instance's identity secret.
	Identity IdentityKeys
	// CookieTTL is the entry cookie lifetime: the management session's
	// absolute lifetime. The session's own validity is checked as well.
	CookieTTL time.Duration
	// SessionCookie is the management session cookie's name; the entry
	// keeps it from every app, whatever it is called.
	SessionCookie string
	// Calls looks up the parties of apps calling apps, and CallKeys derive
	// the callers' tokens; nil Calls answers every call 404 (calls.go).
	Calls    CallParties
	CallKeys CallKeys
	// Workspaces resolves workspace ports for their tickets and tunnels
	// (ADR 0150); Accounts answers for an account by ID, for tickets bound
	// to an account alone. Nil serves no workspace.
	Workspaces Workspaces
	Accounts   Accounts
	Log        *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Service is the app entry.
type Service struct {
	instances     Instances
	tunneler      Tunneler
	sessions      Sessions
	ports         []int
	key           []byte
	identity      IdentityKeys
	cookieTTL     time.Duration
	sessionCookie string
	log           *slog.Logger
	now           func() time.Time
	tickets       ticketTable
	proxy         *reverseProxy
	calls         CallParties
	callKeys      CallKeys
	callProxy     *callProxy
	callSlots     callSlots
	workspaces    Workspaces
	accounts      Accounts
	tunnels       tunnelSlots

	sessMu    sync.Mutex
	sessCache map[string]sessionAnswer
}

type sessionAnswer struct {
	user  User
	valid bool
	at    time.Time
}

// New builds the entry.
func New(o Options) (*Service, error) {
	if o.Instances == nil || o.Tunneler == nil || o.Sessions == nil {
		return nil, errors.New("appentry: Instances, Tunneler and Sessions are required")
	}
	if len(o.Key) < 32 {
		return nil, errors.New("appentry: the cookie key needs at least 32 bytes")
	}
	if len(o.Identity.root) == 0 {
		return nil, errors.New("appentry: the identity keys are required")
	}
	if o.CookieTTL <= 0 {
		return nil, errors.New("appentry: the cookie lifetime must be positive")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	s := &Service{
		instances: o.Instances, tunneler: o.Tunneler, sessions: o.Sessions,
		ports: slices.Clone(o.Ports), key: slices.Clone(o.Key), identity: o.Identity, cookieTTL: o.CookieTTL,
		sessionCookie: o.SessionCookie, log: o.Log, now: o.Now, sessCache: map[string]sessionAnswer{},
		calls: o.Calls, callKeys: o.CallKeys, workspaces: o.Workspaces, accounts: o.Accounts,
	}
	s.proxy = newReverseProxy(s.tunneler, s.log)
	s.callProxy = newCallProxy(s.tunneler, s.log)
	return s, nil
}

// Configured reports whether apps_listen opens any port.
func (s *Service) Configured() bool { return len(s.ports) > 0 }

// Ports are the entry ports, in configuration order.
func (s *Service) Ports() []int { return slices.Clone(s.ports) }

// IssueTicket signs a one-time ticket and returns the entry URL that redeems
// it: the console's scheme and host with the instance's entry port, so the
// address is the one the browser already uses.
func (s *Service) IssueTicket(req TicketRequest) (string, error) {
	if !s.Configured() {
		return "", ErrNotConfigured
	}
	if !slices.Contains(s.ports, req.EntryPort) {
		return "", fmt.Errorf("entry port %d is not in apps_listen", req.EntryPort)
	}
	if strings.TrimSpace(req.InstanceID) == "" || (req.SessionHash == "" && (!req.AccountOnly || s.accounts == nil)) || req.UserID == 0 {
		return "", errors.New("a ticket needs an instance, a session and its user")
	}
	origin, err := parseOrigin(req.ConsoleOrigin)
	if err != nil {
		return "", err
	}
	req.ConsoleOrigin = origin.String()
	ticket, err := s.tickets.issue(req, s.now())
	if err != nil {
		return "", err
	}
	u := url.URL{
		Scheme:   origin.Scheme,
		Host:     net.JoinHostPort(origin.Hostname(), strconv.Itoa(req.EntryPort)),
		Path:     "/",
		RawQuery: url.Values{TicketParam: {ticket}}.Encode(),
	}
	return u.String(), nil
}

// parseOrigin accepts an http(s) origin: scheme and host, nothing else.
func parseOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, fmt.Errorf("console origin %q is not an http(s) origin", raw)
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

// sessionUser asks Sessions at most once per SessionCacheTTL per session.
func (s *Service) sessionUser(hash string) (User, bool) {
	now := s.now()
	s.sessMu.Lock()
	if a, ok := s.sessCache[hash]; ok && now.Sub(a.at) < SessionCacheTTL && !now.Before(a.at) {
		s.sessMu.Unlock()
		return a.user, a.valid
	}
	s.sessMu.Unlock()
	user, valid := s.sessions.SessionUser(hash)
	s.sessMu.Lock()
	if len(s.sessCache) >= maxSessionCache {
		for k, a := range s.sessCache {
			if now.Sub(a.at) >= SessionCacheTTL {
				delete(s.sessCache, k)
			}
		}
		if len(s.sessCache) >= maxSessionCache {
			// Nothing expired: start over rather than grow.
			s.sessCache = map[string]sessionAnswer{}
		}
	}
	s.sessCache[hash] = sessionAnswer{user: user, valid: valid, at: now}
	s.sessMu.Unlock()
	return user, valid
}
