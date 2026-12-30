// Package portgateway serves the ports of the compute containers to the outside
// (ADR 0173): Gateway the HTTP ports to browsers, Relay the TCP ports.
//
// An HTTP port has an address of its own, a host name under a wildcard domain or
// a port of a pool, and never shares the console's origin: what runs in a
// container is its owner's. A public port is open to whoever reaches it; a
// private one takes a browser that came from the console with a ticket, for as
// long as its login may use the container; one with a password takes whoever
// knows that as well. A TCP port is open to whoever reaches it.
package portgateway

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EnterPath signs the browser in to the port. It takes a ticket, posted as the
// form field TicketField by the console, or the port's password, posted as
// passwordField by the gateway's own page.
const (
	EnterPath     = "/.gpuworks/enter"
	TicketField   = "ticket"
	passwordField = "password"
)

const maxEnterForm = 8 << 10

// Target is a port of a container.
type Target struct {
	Container string `json:"c"`
	Port      int    `json:"p"`
}

// Label is the host name of t under the wildcard domain.
func (t Target) Label() string { return strconv.Itoa(t.Port) + "-" + t.Container }

func targetOf(label string) (Target, bool) {
	port, container, ok := strings.Cut(label, "-")
	n, err := strconv.Atoi(port)
	if !ok || err != nil || n < 1 || n > 65535 || (Target{container, n}).Label() != label {
		return Target{}, false
	}
	return Target{Container: container, Port: n}, true
}

// Refusals of Access.
var (
	// ErrNotFound: no such port is open.
	ErrNotFound = errors.New("no such port")
	// ErrDenied: the login may not use the container.
	ErrDenied = errors.New("not allowed")
	// ErrNothingListens: the container runs, and nothing in it answers on
	// the port.
	ErrNothingListens = errors.New("nothing listens on the port")
	// ErrRetry: the way to the container is being restored.
	ErrRetry = errors.New("the container cannot be reached for a moment")
)

// Guard is what stands before a port: nothing when Public, else a console
// login, or also a password when PasswordHash (auth.HashPassword) is set.
type Guard struct {
	Public       bool
	PasswordHash string
}

// Entry finds and reaches what is behind a port of a pool.
type Entry interface {
	// Behind is the target that holds port entry of the pool.
	Behind(ctx context.Context, entry int) (Target, error)
	// Open connects to t.
	Open(ctx context.Context, t Target) (net.Conn, error)
}

// Access answers for the containers. Every answer is read anew.
type Access interface {
	Entry
	// Guard is that of t, a declared HTTP port of a running container;
	// ErrNotFound when it is no such port.
	Guard(ctx context.Context, t Target) (Guard, error)
	// Admit lets a login use t, or refuses with ErrDenied.
	Admit(ctx context.Context, login string, t Target) error
}

// Config is what a Gateway needs.
type Config struct {
	Access Access
	Keys   *Keys
	// Domain is the wildcard domain ports have host names under, "" for a
	// pool of ports.
	Domain string
	// HTTPS: browsers reach the ports over TLS, whoever ends it.
	HTTPS bool
	Limits
	Log *slog.Logger
}

// Gateway serves ports.
type Gateway struct {
	cfg   Config
	proxy *httputil.ReverseProxy

	mu   sync.Mutex
	used map[string]time.Time // tickets taken, until they expire

	// underWay are the requests, upgraded connections included.
	underWay underWay
	guesses  guesses
}

// New returns a gateway.
func New(cfg Config) *Gateway {
	cfg.Limits = cfg.Limits.orDefaults()
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	g := &Gateway{cfg: cfg, used: map[string]time.Time{}, underWay: newUnderWay(cfg.PerContainer), guesses: newGuesses()}
	g.proxy = g.newProxy()
	return g
}

// Wrap serves the host names of ports under the wildcard domain and leaves
// every other request to next, the console's under that domain too.
func (g *Gateway) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ours := g.named(r.Host); ours {
			g.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// named is the port the host name of host, which may have a port of its own,
// stands for under the wildcard domain.
func (g *Gateway) named(host string) (Target, bool) {
	if g.cfg.Domain == "" {
		return Target{}, false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	label, under := strings.CutSuffix(strings.ToLower(host), "."+strings.ToLower(g.cfg.Domain))
	if !under {
		return Target{}, false
	}
	return targetOf(label)
}

// target is the port r is for.
func (g *Gateway) target(r *http.Request) (Target, error) {
	if g.cfg.Domain != "" {
		if t, ok := g.named(r.Host); ok {
			return t, nil
		}
		return Target{}, ErrNotFound
	}
	local, _ := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if local == nil {
		return Target{}, ErrNotFound
	}
	return g.cfg.Access.Behind(r.Context(), local.Port)
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	t, err := g.target(r)
	var guard Guard
	if err == nil {
		guard, err = g.cfg.Access.Guard(r.Context(), t)
	}
	switch {
	case errors.Is(err, ErrNotFound):
		writePage(w, http.StatusNotFound, pageNotFound)
		return
	case err != nil:
		g.failed(w, r, t, err)
		return
	case r.URL.Path == EnterPath:
		g.enter(w, r, t, guard)
		return
	}
	var shown pass
	if !guard.Public {
		if shown = g.shown(r, t); foreign(r) {
			shown = pass{}
		}
		if err := g.admit(r.Context(), guard, shown, t); err != nil {
			g.refused(w, r, t, guard, err)
			return
		}
	}
	ctx, cancel := context.WithCancel(context.WithValue(r.Context(), targetKey{}, t))
	defer cancel()
	under := &visit{target: t, pass: shown, cancel: cancel}
	if !g.underWay.begin(under) {
		writePage(w, http.StatusServiceUnavailable, pageBusy)
		return
	}
	defer g.underWay.end(under)
	g.proxy.ServeHTTP(w, r.WithContext(ctx))
}

// admit lets a pass in to t behind guard, or refuses with ErrDenied.
func (g *Gateway) admit(ctx context.Context, guard Guard, p pass, t Target) error {
	switch {
	case guard.Public:
		return nil
	case p.Login != "":
		return g.cfg.Access.Admit(ctx, p.Login, t)
	case p.Password != "" && guard.PasswordHash != "" && p.Password == fingerprint(guard.PasswordHash):
		return nil
	}
	return ErrDenied
}

// refused says what would let the browser in.
func (g *Gateway) refused(w http.ResponseWriter, r *http.Request, t Target, guard Guard, err error) {
	switch {
	case !errors.Is(err, ErrDenied):
		g.failed(w, r, t, err)
	case guard.PasswordHash != "":
		writePasswordPage(w, http.StatusForbidden, pagePassword)
	default:
		writePage(w, http.StatusForbidden, pageSignIn)
	}
}

// failed answers a request the server could not decide on: not a refusal, and
// never an open door.
func (g *Gateway) failed(w http.ResponseWriter, r *http.Request, t Target, err error) {
	if r.Context().Err() == nil {
		g.cfg.Log.Warn("container port: access check failed", "container", t.Container, "port", t.Port, "err", err)
	}
	writePage(w, http.StatusServiceUnavailable, pageRetry)
}

// foreign reports a request another site's page makes in the browser's name.
// Containers under one domain, or on one host, are the same site to a browser,
// which would send the cookie of one along with requests made by another.
func foreign(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err != nil || !strings.EqualFold(u.Host, r.Host)
}

// Watch re-checks the requests under way from time to time until ctx ends.
func (g *Gateway) Watch(ctx context.Context) { watch(ctx, g.cfg.RecheckEvery, g.Recheck) }

// Recheck ends the requests under way that would not be let in now: those to
// container, or all for "". A check that cannot be answered ends nothing.
func (g *Gateway) Recheck(ctx context.Context, container string) {
	g.underWay.recheck(container, func(t Target, p pass) error {
		guard, err := g.cfg.Access.Guard(ctx, t)
		if err != nil {
			return err
		}
		return g.admit(ctx, guard, p, t) // refuses who came while it was public
	})
}
