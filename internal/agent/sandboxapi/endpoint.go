package sandboxapi

import (
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// maxExecs bounds the remembered exec → container map; past it the map is
// dropped and lookups fall back to asking the daemon.
const maxExecs = 4096

// endpoint is one app instance's sandbox API server.
type endpoint struct {
	id string
	// hostDir is the directory holding the endpoint's socket, bound into
	// the app container.
	hostDir string
	// agent is the state directory of the agent serving the endpoint,
	// labelled on every container it creates (runtime.LabelStateDir); ""
	// labels none.
	agent    string
	upstream *upstream
	puller   ImagePuller
	log      *slog.Logger
	proxy    *httputil.ReverseProxy
	server   *http.Server

	mu     sync.Mutex
	limits proto.SandboxLimits
	execs  map[string]string // exec ID → full container ID, both owned
	conns  map[net.Conn]struct{}
	closed bool

	// createMu serializes container creation so the MaxContainers check and
	// the create it admits are not interleaved with another create.
	createMu sync.Mutex

	statusMu   sync.Mutex
	cached     proto.AppSandboxStatus
	cachedAt   time.Time
	refreshing bool
	wg         sync.WaitGroup
}

func newEndpoint(id string, limits proto.SandboxLimits, up *upstream, puller ImagePuller, log *slog.Logger) *endpoint {
	ep := &endpoint{
		id:       id,
		upstream: up,
		puller:   puller,
		log:      log,
		limits:   limits,
		execs:    map[string]string{},
		conns:    map[net.Conn]struct{}{},
		cached:   proto.AppSandboxStatus{Available: true},
	}
	ep.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = upstreamHost
			pr.Out.Host = upstreamHost
		},
		Transport:     up.transport,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Warn("sandbox upstream call failed", "method", r.Method, "path", r.URL.Path, "err", err)
			writeError(w, http.StatusBadGateway, "gpuworks sandbox: docker daemon unavailable: %v", err)
		},
	}
	ep.server = newServer(ep)
	return ep
}

func (ep *endpoint) serve(ln net.Listener) {
	go func() {
		if err := ep.server.Serve(ln); err != nil && err != http.ErrServerClosed {
			ep.log.Warn("sandbox endpoint stopped serving", "err", err)
		}
	}()
}

// close stops the server and drops the connections it handed over to the
// daemon (exec streams), which http.Server.Close does not track.
func (ep *endpoint) close() {
	_ = ep.server.Close()
	ep.mu.Lock()
	ep.closed = true
	for c := range ep.conns {
		_ = c.Close()
	}
	ep.conns = map[net.Conn]struct{}{}
	ep.mu.Unlock()
	ep.wg.Wait()
}

func (ep *endpoint) setLimits(l proto.SandboxLimits) {
	ep.mu.Lock()
	ep.limits = l
	ep.mu.Unlock()
}

func (ep *endpoint) currentLimits() proto.SandboxLimits {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	return ep.limits
}

// trackSplice registers the two connections of a spliced upgrade; false when
// the endpoint is already closed and they must be dropped.
func (ep *endpoint) trackSplice(client, up net.Conn) bool {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	if ep.closed {
		return false
	}
	ep.conns[client] = struct{}{}
	ep.conns[up] = struct{}{}
	ep.wg.Add(1)
	return true
}

// untrackSplice closes and forgets a spliced pair.
func (ep *endpoint) untrackSplice(client, up net.Conn) {
	_ = client.Close()
	_ = up.Close()
	ep.mu.Lock()
	delete(ep.conns, client)
	delete(ep.conns, up)
	ep.mu.Unlock()
	ep.wg.Done()
}

func (ep *endpoint) rememberExec(execID, containerID string) {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	if len(ep.execs) >= maxExecs {
		ep.execs = map[string]string{}
	}
	ep.execs[execID] = containerID
}

func (ep *endpoint) execOwner(execID string) (string, bool) {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	c, ok := ep.execs[execID]
	return c, ok
}

func (ep *endpoint) forgetContainer(containerID string) {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	for e, c := range ep.execs {
		if c == containerID {
			delete(ep.execs, e)
		}
	}
}
