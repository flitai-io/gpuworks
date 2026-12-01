package main

import (
	"os"
	"strings"
	"sync"
	"time"
)

// A remote may be reachable along more than one network path: the host that
// runs the syncer can lose github.com directly while a proxy still reaches it,
// and the other way round. Each git command against such a remote tries the
// path that last worked first and, when that fails, the next one, so a
// broken path costs one attempt instead of the whole cycle.

// routeAttemptTimeout bounds one attempt, so a path that hangs (a TLS
// handshake that never finishes) leaves time for the next one in the cycle.
const routeAttemptTimeout = 2 * time.Minute

// route is one way to reach a remote: through an HTTP proxy, or direct when
// Proxy is empty.
type route struct {
	Name  string // for logs: "proxy" or "direct"; never the proxy URL, which may carry credentials
	Proxy string
}

// routes is shared by every copy of a remote, so a fallback found by one
// command is where the next command starts.
type routes struct {
	mu        sync.Mutex
	list      []route
	preferred int
}

func newRoutes(list ...route) *routes {
	return &routes{list: list}
}

// order is the routes to try, the one that last worked first.
func (r *routes) order() []route {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]route, 0, len(r.list))
	for i := range r.list {
		out = append(out, r.list[(r.preferred+i)%len(r.list)])
	}
	return out
}

func (r *routes) prefer(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, rt := range r.list {
		if rt.Name == name {
			r.preferred = i
		}
	}
}

var proxyEnv = []string{"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY", "no_proxy", "NO_PROXY"}

// env is the process environment with the proxy settings replaced by this
// route's: none at all for direct, the proxy for every URL otherwise.
func (rt route) env(base []string) []string {
	out := make([]string, 0, len(base)+3)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, p := range proxyEnv {
			drop = drop || name == p
		}
		if !drop {
			out = append(out, kv)
		}
	}
	if rt.Proxy != "" {
		out = append(out, "http_proxy="+rt.Proxy, "https_proxy="+rt.Proxy, "HTTPS_PROXY="+rt.Proxy)
	}
	return out
}

// environ is os.Environ, a variable so tests can see what a command ran with.
var environ = os.Environ
