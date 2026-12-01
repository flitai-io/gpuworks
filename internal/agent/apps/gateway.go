package apps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"syscall"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// errNotConnected: no server connection appeared within the gateway wait.
var errNotConnected = errors.New("agent is not connected to the server")

// gatewayLink is the live server connection's gateway opener. Between two
// connections it is nil; a gateway connection then waits for the next one
// (Config.GatewayWait) rather than failing at once.
type gatewayLink struct {
	mu    sync.Mutex
	open  Opener
	ready chan struct{} // closed when an opener is set; nil until someone waits
}

func (l *gatewayLink) set(open Opener) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open = open
	if open != nil && l.ready != nil {
		close(l.ready)
		l.ready = nil
	}
}

func (l *gatewayLink) current() (Opener, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open != nil {
		return l.open, nil
	}
	if l.ready == nil {
		l.ready = make(chan struct{})
	}
	return nil, l.ready
}

// dial opens a gateway stream for id, waiting up to wait for a connection.
func (l *gatewayLink) dial(ctx context.Context, id string, wait time.Duration) (net.Conn, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		open, ready := l.current()
		if open != nil {
			return open(ctx, id)
		}
		select {
		case <-ready:
		case <-timer.C:
			return nil, errNotConnected
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// endpoint is an instance's node-local gateway endpoint: a loopback listener
// whose every connection is carried to the server's /v1 gateway on a gateway
// stream. Its connections end with it.
type endpoint struct {
	port   int
	ln     net.Listener
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// ensureEndpoint gives the instance the endpoint spec names (none for port
// 0), replacing one on another port.
func (w *worker) ensureEndpoint(spec proto.AppDesiredState) (code, message string) {
	if w.ep != nil && w.ep.port == spec.GatewayPort {
		return "", ""
	}
	w.closeEndpoint()
	if spec.GatewayPort <= 0 {
		return "", ""
	}
	ep, err := w.m.listenGateway(w.id, spec.GatewayPort)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return proto.ErrorAppPortInUse, fmt.Sprintf("gateway port %d is already in use on this node", spec.GatewayPort)
		}
		return proto.ErrorAppStart, "gateway endpoint: " + err.Error()
	}
	w.ep = ep
	return "", ""
}

func (w *worker) closeEndpoint() {
	if w.ep == nil {
		return
	}
	w.ep.close()
	w.ep = nil
}

func (m *Manager) listenGateway(id string, port int) (*endpoint, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(m.ctx)
	ep := &endpoint{port: port, ln: ln, cancel: cancel}
	ep.wg.Add(1)
	go func() {
		defer ep.wg.Done()
		for {
			local, err := ln.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
					return
				}
				// Out of descriptors, say: the endpoint stays, the
				// connection is lost.
				m.log.Warn("app gateway accept failed", "app_instance", id, "err", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(100 * time.Millisecond):
				}
				continue
			}
			ep.wg.Add(1)
			go func() {
				defer ep.wg.Done()
				m.serveGateway(ctx, id, local)
			}()
		}
	}()
	return ep, nil
}

func (ep *endpoint) close() {
	ep.cancel()
	_ = ep.ln.Close()
	ep.wg.Wait()
}

// serveGateway carries one app connection to the server.
func (m *Manager) serveGateway(ctx context.Context, id string, local net.Conn) {
	remote, err := m.link.dial(ctx, id, m.cfg.GatewayWait)
	if err != nil {
		m.log.Debug("app gateway connection refused", "app_instance", id, "err", err)
		_ = local.Close()
		return
	}
	bridge(ctx, local, remote)
}

// bridge copies an app connection and its gateway stream both ways until
// the response side ends, as the tunnel does for server streams: the app
// finishing its request (half-close) is passed on and the response is still
// read; the server ending the stream, or ctx, closes both.
func bridge(ctx context.Context, local, remote net.Conn) {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(remote, local)
		closeWrite(remote)
	}()
	go func() {
		_, _ = io.Copy(local, remote)
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	_ = local.Close()
	_ = remote.Close()
	<-done
}

func closeWrite(c net.Conn) {
	if half, ok := c.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
		return
	}
	_ = c.Close()
}
