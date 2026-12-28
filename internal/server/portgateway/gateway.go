// Package portgateway serves the HTTP ports of the compute containers to
// browsers (ADR 0173). A port has an address of its own, a host name under a
// wildcard domain or a port of a pool, and never shares the console's origin:
// what runs in a container is its owner's. A public port is open to whoever
// reaches it; a private one takes a browser that came from the console with a
// ticket, for as long as its login may use the container.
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

// EnterPath takes a ticket, posted as the form field TicketField by the
// console, and signs the browser in to the port.
const (
	EnterPath   = "/.gpuworks/enter"
	TicketField = "ticket"
)

const (
	defaultRecheckEvery = 30 * time.Second
	defaultPerContainer = 512
	maxTicketForm       = 8 << 10
)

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

// Access answers for the containers. Every answer is read anew.
type Access interface {
	// Public reports whether t, a declared HTTP port of a running container,
	// is open to everybody; ErrNotFound when it is no such port.
	Public(ctx context.Context, t Target) (bool, error)
	// Behind is the target that holds port entry of the pool.
	Behind(ctx context.Context, entry int) (Target, error)
	// Admit lets a login use t, or refuses with ErrDenied.
	Admit(ctx context.Context, login string, t Target) error
	// Open connects to t.
	Open(ctx context.Context, t Target) (net.Conn, error)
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
	// RecheckEvery bounds how long a request that is under way outlives a
	// permission withdrawn on another member; PerContainer caps the requests
	// under way to one container. Zero takes the defaults.
	RecheckEvery time.Duration
	PerContainer int
	Log          *slog.Logger
}

// Gateway serves ports.
type Gateway struct {
	cfg   Config
	proxy *httputil.ReverseProxy

	mu     sync.Mutex
	active map[string]map[*request]struct{} // by container
	used   map[string]time.Time             // tickets taken, until they expire
}

// request is one request under way, an upgraded connection included.
type request struct {
	target Target
	login  string // "" on a public port
	cancel context.CancelFunc
}

// New returns a gateway.
func New(cfg Config) *Gateway {
	if cfg.RecheckEvery == 0 {
		cfg.RecheckEvery = defaultRecheckEvery
	}
	if cfg.PerContainer == 0 {
		cfg.PerContainer = defaultPerContainer
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	g := &Gateway{cfg: cfg, active: map[string]map[*request]struct{}{}, used: map[string]time.Time{}}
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
	var public bool
	if err == nil {
		public, err = g.cfg.Access.Public(r.Context(), t)
	}
	switch {
	case errors.Is(err, ErrNotFound):
		writePage(w, http.StatusNotFound, pageNotFound)
		return
	case err != nil:
		g.failed(w, r, t, err)
		return
	case r.URL.Path == EnterPath:
		g.enter(w, r, t)
		return
	}
	login := ""
	if !public {
		var ok bool
		if login, ok = g.login(r, t); !ok || foreign(r) {
			writePage(w, http.StatusForbidden, pageSignIn)
			return
		}
		if err := g.cfg.Access.Admit(r.Context(), login, t); err != nil {
			g.refused(w, r, t, err)
			return
		}
	}
	ctx, cancel := context.WithCancel(context.WithValue(r.Context(), targetKey{}, t))
	defer cancel()
	under := &request{target: t, login: login, cancel: cancel}
	if !g.begin(under) {
		writePage(w, http.StatusServiceUnavailable, pageBusy)
		return
	}
	defer g.end(under)
	g.proxy.ServeHTTP(w, r.WithContext(ctx))
}

func (g *Gateway) refused(w http.ResponseWriter, r *http.Request, t Target, err error) {
	if errors.Is(err, ErrDenied) {
		writePage(w, http.StatusForbidden, pageSignIn)
		return
	}
	g.failed(w, r, t, err)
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

// begin counts a request in, unless its container has too many.
func (g *Gateway) begin(r *request) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	of := g.active[r.target.Container]
	if len(of) >= g.cfg.PerContainer {
		return false
	}
	if of == nil {
		of = map[*request]struct{}{}
		g.active[r.target.Container] = of
	}
	of[r] = struct{}{}
	return true
}

func (g *Gateway) end(r *request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	of := g.active[r.target.Container]
	if delete(of, r); len(of) == 0 {
		delete(g.active, r.target.Container)
	}
}

// Watch re-checks the requests under way from time to time until ctx ends.
func (g *Gateway) Watch(ctx context.Context) {
	tick := time.NewTicker(g.cfg.RecheckEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			g.Recheck(ctx, "")
		}
	}
}

// Recheck ends the requests under way that would not be let in now: those to
// container, or all for "". A check that cannot be answered ends nothing.
func (g *Gateway) Recheck(ctx context.Context, container string) {
	type key struct {
		target Target
		login  string
	}
	under := map[key][]*request{}
	g.mu.Lock()
	for id, of := range g.active {
		if container != "" && id != container {
			continue
		}
		for r := range of {
			k := key{r.target, r.login}
			under[k] = append(under[k], r)
		}
	}
	g.mu.Unlock()
	for k, requests := range under {
		public, err := g.cfg.Access.Public(ctx, k.target)
		if err == nil && !public {
			err = ErrDenied // who came while it was public
			if k.login != "" {
				err = g.cfg.Access.Admit(ctx, k.login, k.target)
			}
		}
		if errors.Is(err, ErrDenied) || errors.Is(err, ErrNotFound) {
			for _, r := range requests {
				r.cancel()
			}
		}
	}
}
