package apps

import (
	"context"
	"crypto/hmac"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The apps gateway serves the connections apps make to their node-local
// endpoint, each arriving as one hub stream (proto.StreamGateway). Below
// /v1 it serves the platform's own /v1 handler: API-key authentication,
// deployed models only, request records as for any client; a request is
// admitted only with the gateway key of the instance whose node opened the
// stream, and only when its app asks for gateway access. Below /apps it
// hands the request to the calls handler (apps calling apps), which admits
// it by the instance's apps token instead. One long-lived http.Server
// serves them all from a listener the hub feeds.

// gatewayReadHeaderTimeout bounds a request's header; nothing bounds a body
// or a response, which may stream for as long as a generation runs.
const gatewayReadHeaderTimeout = 30 * time.Second

// gatewayOwnerTTL bounds how long the gateway trusts what it read of an
// instance (its node and key) before reading it again. A key that does not
// match is re-read at once, so a reset key works immediately.
const gatewayOwnerTTL = 10 * time.Second

// gatewayShutdownGrace is how long Run lets requests in flight finish.
const gatewayShutdownGrace = 3 * time.Second

// gatewayOwnersMax bounds the instances whose owner is remembered.
const gatewayOwnersMax = 4096

// KeyResolver says which API key a presented secret is (its ID), if it is a
// valid one.
type KeyResolver func(presented string) (keyID uint, ok bool)

// CallFrom is where a request below /apps came from: the instance whose
// endpoint it was made to and the node whose agent carried it. Neither is
// proof of who is calling; the apps token is.
type CallFrom struct {
	InstanceID string
	NodeUUID   string
	// RunID is set when the stream came from a job run's endpoint (its
	// Ref was the run's ID); InstanceID is then empty, the run's party
	// says which instance it acts as (Service.RunParty).
	RunID string
}

// CallHandler serves a request an app made below /apps.
type CallHandler func(w http.ResponseWriter, r *http.Request, from CallFrom)

// Gateway serves app gateway streams.
type Gateway struct {
	svc     *Service
	keys    KeyResolver
	log     *slog.Logger
	handler http.Handler

	runMu    sync.Mutex
	ln       *connListener // nil while not running
	calls    CallHandler   // nil until SetCalls
	platform CallHandler   // nil until SetPlatform

	owners gatewayOwners
	now    func() time.Time
}

// gatewayOwners remembers each instance's node and key for a while.
type gatewayOwners struct {
	mu   sync.Mutex
	byID map[string]gatewayOwner
}

type gatewayOwner struct {
	nodeUUID string
	keyID    uint
	// gateway says the instance's app asks for gateway access and was
	// granted it; declared that it asks for it.
	gateway  bool
	declared bool
	read     time.Time
}

// NewGateway builds the gateway in front of v1, the platform's /v1 handler.
func NewGateway(svc *Service, keys KeyResolver, v1 http.Handler, log *slog.Logger) *Gateway {
	if log == nil {
		log = slog.Default()
	}
	g := &Gateway{svc: svc, keys: keys, log: log, now: time.Now}
	mux := http.NewServeMux()
	mux.Handle("/v1/", g.authorize(v1))
	// /apps is dispatched before the mux: the mux would redirect a path
	// with "..", "." or empty segments to its cleaned form, and the calls
	// handler refuses such a path instead.
	g.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == AppsPathPrefix || strings.HasPrefix(r.URL.Path, AppsPathPrefix+"/") {
			g.serveCalls(w, r)
			return
		}
		if r.URL.Path == PlatformPathPrefix || strings.HasPrefix(r.URL.Path, PlatformPathPrefix+"/") {
			g.servePlatform(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
	return g
}

// SetCalls sets the handler of requests below /apps; until it is set they
// are answered 404.
func (g *Gateway) SetCalls(h CallHandler) {
	g.runMu.Lock()
	g.calls = h
	g.runMu.Unlock()
}

// SetPlatform sets the handler of requests below /platform (the platform
// API for an instance's own job runs); until it is set they are answered
// 404.
func (g *Gateway) SetPlatform(h CallHandler) {
	g.runMu.Lock()
	g.platform = h
	g.runMu.Unlock()
}

func (g *Gateway) servePlatform(w http.ResponseWriter, r *http.Request) {
	from, ok := r.Context().Value(appConnKey{}).(*appConn)
	g.runMu.Lock()
	platform := g.platform
	g.runMu.Unlock()
	if !ok || platform == nil {
		http.NotFound(w, r)
		return
	}
	platform(w, r, CallFrom{InstanceID: from.appID, NodeUUID: from.nodeUUID, RunID: from.runID})
}

func (g *Gateway) serveCalls(w http.ResponseWriter, r *http.Request) {
	from, ok := r.Context().Value(appConnKey{}).(*appConn)
	g.runMu.Lock()
	calls := g.calls
	g.runMu.Unlock()
	if !ok || calls == nil {
		http.NotFound(w, r)
		return
	}
	calls(w, r, CallFrom{InstanceID: from.appID, NodeUUID: from.nodeUUID, RunID: from.runID})
}

// Run serves streams until ctx ends, then lets the requests in flight finish
// for a few seconds before closing their connections. A stream arriving
// while it is not running is closed.
func (g *Gateway) Run(ctx context.Context) {
	ln := newConnListener()
	server := &http.Server{
		Handler:           g.handler,
		ReadHeaderTimeout: gatewayReadHeaderTimeout,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if from, ok := c.(*appConn); ok {
				return context.WithValue(ctx, appConnKey{}, from)
			}
			return ctx
		},
	}
	g.runMu.Lock()
	g.ln = ln
	g.runMu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			g.log.Warn("apps gateway stopped", "err", err)
		}
	}()
	<-ctx.Done()
	g.runMu.Lock()
	g.ln = nil
	g.runMu.Unlock()
	shutdown, cancel := context.WithTimeout(context.Background(), gatewayShutdownGrace)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		_ = server.Close()
	}
	<-done
}

// ServeConn hands one gateway stream on node nodeUUID to the server: of
// instance ref, or of job run ref's endpoint. It owns c from the call on.
func (g *Gateway) ServeConn(nodeUUID, ref string, c net.Conn) {
	g.runMu.Lock()
	ln := g.ln
	g.runMu.Unlock()
	conn := &appConn{Conn: c, nodeUUID: nodeUUID}
	switch {
	case proto.ValidAppID(ref):
		conn.appID = ref
	case proto.ValidAppJobRunID(ref):
		conn.runID = ref
	default:
		ln = nil
	}
	if ln == nil || !ln.push(conn) {
		_ = c.Close()
	}
}

// appConn is a gateway stream and the instance (or job run) it came from.
type appConn struct {
	net.Conn
	nodeUUID string
	appID    string
	runID    string
}

// CloseWrite half-closes as the stream does; net/http uses it to finish a
// response cleanly.
func (c *appConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

type appConnKey struct{}

// authorize admits a request only with the gateway key of the instance the
// stream came from, placed on the node that opened the stream.
func (g *Gateway) authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		from, ok := r.Context().Value(appConnKey{}).(*appConn)
		if !ok {
			gatewayError(w, http.StatusForbidden, messages.ErrorForbidden, "not an app gateway connection")
			return
		}
		presented := auth.BearerToken(r.Header.Get("Authorization"))
		if from.runID != "" {
			g.authorizeRun(w, r, from, presented, next)
			return
		}
		keyID, ok := uint(0), false
		if presented != "" && g.keys != nil {
			keyID, ok = g.keys(presented)
		}
		if !ok {
			gatewayError(w, http.StatusUnauthorized, messages.ErrorUnauthorized, "invalid or missing API key")
			return
		}
		owned, owner := g.owns(from, keyID)
		switch {
		case !owned:
			gatewayError(w, http.StatusForbidden, messages.ErrorForbidden, "the API key is not this app instance's gateway key")
			return
		case !owner.declared:
			// The endpoint is there for calling apps and the platform API;
			// models are another permission (x-gpuworks.gateway).
			gatewayError(w, http.StatusForbidden, messages.ErrorForbidden, "this app instance does not ask for gateway access")
			return
		case !owner.gateway:
			gatewayError(w, http.StatusForbidden, messages.ErrorAppGrantMissing, "this app instance was not granted gateway access")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// authorizeRun admits a request a job run's endpoint carried: with the
// run's gateway key, while the run has not ended and has a rank on the node
// that carried it, when its job declares gateway access and its app was
// granted it. The request then goes on with the instance's own gateway
// key: a run's model calls are its instance's (ADR 0111).
func (g *Gateway) authorizeRun(w http.ResponseWriter, r *http.Request, from *appConn, presented string, next http.Handler) {
	party, ok := g.svc.RunParty(from.runID, from.nodeUUID)
	want := ""
	if ok {
		want = g.svc.RunGatewayKey(from.runID)
	}
	if want == "" || presented == "" || !hmac.Equal([]byte(presented), []byte(want)) {
		gatewayError(w, http.StatusUnauthorized, messages.ErrorUnauthorized, "invalid or missing gateway key")
		return
	}
	switch {
	case !party.DeclaresGateway:
		gatewayError(w, http.StatusForbidden, messages.ErrorForbidden, "this job does not ask for gateway access")
		return
	case !party.Gateway:
		gatewayError(w, http.StatusForbidden, messages.ErrorAppGrantMissing, "this app was not granted gateway access")
		return
	}
	key, err := g.svc.store.AppGatewayKey(party.ID)
	if err != nil || key == "" {
		gatewayError(w, http.StatusForbidden, messages.ErrorForbidden, "the instance has no gateway key")
		return
	}
	r.Header.Set("Authorization", "Bearer "+key)
	next.ServeHTTP(w, r)
}

// owns reports whether keyID is the gateway key of from's instance and the
// instance is placed on from's node, and what it read of the instance
// (whether its app asks for gateway access and was granted it).
func (g *Gateway) owns(from *appConn, keyID uint) (bool, gatewayOwner) {
	g.owners.mu.Lock()
	owner, cached := g.owners.byID[from.appID]
	g.owners.mu.Unlock()
	fresh := cached && g.now().Sub(owner.read) < gatewayOwnerTTL
	if fresh && owner.nodeUUID == from.nodeUUID && owner.keyID == keyID {
		return true, owner
	}
	row, err := g.svc.store.AppInstanceByID(from.appID)
	if err != nil {
		g.forget(from.appID)
		return false, gatewayOwner{}
	}
	node, err := g.svc.store.AppNodeByID(row.NodeID)
	if err != nil {
		return false, gatewayOwner{}
	}
	owner = gatewayOwner{nodeUUID: node.UUID, keyID: row.GatewayKeyID, read: g.now()}
	if app, spec, err := g.svc.installed(row.App); err == nil {
		res := spec.Resident()
		owner.declared = res != nil && res.Gateway
		owner.gateway = owner.declared && app.Granted(appspec.CapGateway)
	}
	g.owners.mu.Lock()
	if g.owners.byID == nil || len(g.owners.byID) >= gatewayOwnersMax {
		g.owners.byID = map[string]gatewayOwner{}
	}
	g.owners.byID[from.appID] = owner
	g.owners.mu.Unlock()
	return node.UUID == from.nodeUUID && row.GatewayKeyID == keyID, owner
}

func (g *Gateway) forget(appID string) {
	g.owners.mu.Lock()
	delete(g.owners.byID, appID)
	g.owners.mu.Unlock()
}

// gatewayError answers in the gateway's error shape.
func gatewayError(w http.ResponseWriter, status int, code, msg string) {
	typ := "permission_error"
	if status == http.StatusUnauthorized {
		typ = "authentication_error"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(messages.NewProductError(code, msg, nil).GatewayBody(typ))
}

// connListener is a net.Listener whose connections are handed to it.
type connListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newConnListener() *connListener {
	return &connListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

// push hands c to Accept; false when the listener is closed.
func (l *connListener) push(c net.Conn) bool {
	select {
	case l.conns <- c:
		return true
	case <-l.closed:
		return false
	}
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *connListener) Addr() net.Addr { return gatewayAddr{} }

type gatewayAddr struct{}

func (gatewayAddr) Network() string { return "gpuworks-gateway" }
func (gatewayAddr) String() string  { return "apps-gateway" }
