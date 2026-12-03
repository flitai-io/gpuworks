package hub

import (
	"net"
	"sync"

	"github.com/libp2p/go-yamux/v5"

	"gpuworks.ai/gpuworks/internal/proto"
)

// Gateway streams: an app reaches the platform's /v1 gateway through an
// endpoint its agent listens on at the node's loopback; every connection to
// it becomes one stream the agent opens toward the server, on its data lane,
// or on the session of a single-lane agent (which has no data lane).

// gatewayStreamsPerNode caps the gateway streams one node holds open at
// once, across its lanes; past it a new stream is reset, which the app sees
// as a refused connection. A variable so tests can shrink it.
var gatewayStreamsPerNode = 256

// gatewaySlots bounds a node's open gateway streams.
type gatewaySlots struct {
	once  sync.Once
	slots chan struct{}
}

func (g *gatewaySlots) get() chan struct{} {
	g.once.Do(func() { g.slots = make(chan struct{}, gatewayStreamsPerNode) })
	return g.slots
}

// acceptSessionStreams serves the gateway streams a single-lane agent opens
// on its one session, until the session closes. Nothing else is accepted
// there after the ctrl stream: any other kind is reset.
func (s *Session) acceptSessionStreams(ysess *yamux.Session) {
	for {
		stream, err := ysess.AcceptStream()
		if err != nil {
			return
		}
		hdr, ok := s.agentStreamHeader(stream)
		if !ok || hdr.Kind != proto.StreamGateway {
			_ = stream.Reset()
			continue
		}
		s.serveGateway(hdr, stream)
	}
}

// gatewayStream is a gateway stream as the handler gets it: the yamux stream
// itself, or the data lane's view of it (laneStream), which a retirement of
// the lane resets like any stream but a tunnel (ADR 0096).
type gatewayStream interface {
	net.Conn
	Reset() error
}

// serveGateway hands a gateway stream to the gateway handler, within the
// node's stream slots.
func (s *Session) serveGateway(hdr proto.StreamHeader, conn gatewayStream) {
	handler := s.hub.gatewayHandler()
	if handler == nil || (!proto.ValidAppID(hdr.Ref) && !proto.ValidAppJobRunID(hdr.Ref)) {
		s.hub.log.Debug("refuse gateway stream", "node", s.NodeUUID, "ref", hdr.Ref)
		_ = conn.Reset()
		return
	}
	slots := s.gateway.get()
	select {
	case slots <- struct{}{}:
	default:
		s.hub.log.Warn("gateway stream refused: too many open for the node", "node", s.NodeUUID, "limit", gatewayStreamsPerNode)
		_ = conn.Reset()
		return
	}
	release := sync.OnceFunc(func() { <-slots })
	handler(s.NodeUUID, hdr.Ref, &gatewayConn{Conn: conn, release: release})
}

// gatewayConn gives its node's stream slot back when it is closed.
type gatewayConn struct {
	net.Conn
	release func()
}

func (c *gatewayConn) Close() error {
	err := c.Conn.Close()
	c.release()
	return err
}

// CloseWrite half-closes as the stream does; net/http uses it to finish a
// response cleanly.
func (c *gatewayConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
