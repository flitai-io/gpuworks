package apps

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The apps gateway serves the connections apps make to their node-local
// gateway endpoint, each arriving as one hub stream (proto.StreamGateway),
// with the platform's own /v1 handler: API-key authentication, deployed
// models only, request records as for any client. One long-lived
// http.Server serves them all from a listener the hub feeds. A request is
// admitted only with the gateway key of the instance whose node opened the
// stream.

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

// Gateway serves app gateway streams.
type Gateway struct {
	svc     *Service
	keys    KeyResolver
	log     *slog.Logger
	handler http.Handler

	runMu sync.Mutex
	ln    *connListener // nil while not running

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
	read     time.Time
}

// NewGateway builds the gateway in front of v1, the platform's /v1 handler.
func NewGateway(svc *Service, keys KeyResolver, v1 http.Handler, log *slog.Logger) *Gateway {
	if log == nil {
		log = slog.Default()
	}
	g := &Gateway{svc: svc, keys: keys, log: log, now: time.Now}
	mux := http.NewServeMux()
	mux.Handle("/v1/", v1)
	g.handler = g.authorize(mux)
	return g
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

// ServeConn hands one gateway stream of instance appID on node nodeUUID to
// the server. It owns c from the call on.
func (g *Gateway) ServeConn(nodeUUID, appID string, c net.Conn) {
	g.runMu.Lock()
	ln := g.ln
	g.runMu.Unlock()
	if ln == nil || !proto.ValidAppID(appID) || !ln.push(&appConn{Conn: c, nodeUUID: nodeUUID, appID: appID}) {
		_ = c.Close()
	}
}

// appConn is a gateway stream and the instance it came from.
type appConn struct {
	net.Conn
	nodeUUID string
	appID    string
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
		keyID, ok := uint(0), false
		if presented != "" && g.keys != nil {
			keyID, ok = g.keys(presented)
		}
		if !ok {
			gatewayError(w, http.StatusUnauthorized, messages.ErrorUnauthorized, "invalid or missing API key")
			return
		}
		if !g.owns(from, keyID) {
			gatewayError(w, http.StatusForbidden, messages.ErrorForbidden, "the API key is not this app instance's gateway key")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// owns reports whether keyID is the gateway key of from's instance and the
// instance is placed on from's node.
func (g *Gateway) owns(from *appConn, keyID uint) bool {
	g.owners.mu.Lock()
	owner, cached := g.owners.byID[from.appID]
	g.owners.mu.Unlock()
	fresh := cached && g.now().Sub(owner.read) < gatewayOwnerTTL
	if fresh && owner.nodeUUID == from.nodeUUID && owner.keyID == keyID {
		return true
	}
	row, err := g.svc.store.AppInstanceByID(from.appID)
	if err != nil {
		g.forget(from.appID)
		return false
	}
	node, err := g.svc.store.AppNodeByID(row.NodeID)
	if err != nil {
		return false
	}
	g.owners.mu.Lock()
	if g.owners.byID == nil || len(g.owners.byID) >= gatewayOwnersMax {
		g.owners.byID = map[string]gatewayOwner{}
	}
	g.owners.byID[from.appID] = gatewayOwner{nodeUUID: node.UUID, keyID: row.GatewayKeyID, read: g.now()}
	g.owners.mu.Unlock()
	return node.UUID == from.nodeUUID && row.GatewayKeyID == keyID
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
