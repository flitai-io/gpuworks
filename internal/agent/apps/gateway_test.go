package apps

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// fakeHub is the server's side of gateway streams: each Opener call hands
// back one end of a pipe and the hub serves the other like an HTTP server
// that reads the whole request before answering.
type fakeHub struct {
	mu     sync.Mutex
	refs   []string
	err    error
	served chan net.Conn
}

func newFakeHub() *fakeHub { return &fakeHub{served: make(chan net.Conn, 8)} }

func (h *fakeHub) open(_ context.Context, id string) (net.Conn, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refs = append(h.refs, id)
	if h.err != nil {
		return nil, h.err
	}
	agent, hub := tcpPair()
	h.served <- hub
	return agent, nil
}

// tcpPair is a connected loopback pair: unlike net.Pipe, each end can
// half-close, as a yamux stream can.
func tcpPair() (net.Conn, net.Conn) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		accepted <- c
	}()
	dialed, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		panic(err)
	}
	return dialed, <-accepted
}

func gatewayHarness(t *testing.T, hub *fakeHub) (*harness, proto.AppDesiredState) {
	t.Helper()
	h := newHarness(t)
	if hub != nil {
		h.m.BindGateway(hub.open)
	}
	spec := h.spec()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	return h, spec
}

func dialGateway(t *testing.T, spec proto.AppDesiredState) *net.TCPConn {
	t.Helper()
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(spec.GatewayPort))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.(*net.TCPConn)
}

// The app finishing its request (half-close) does not end the connection:
// the response still comes back, then the connection ends.
func TestGatewayCarriesRequestAndResponseWithHalfClose(t *testing.T) {
	hub := newFakeHub()
	_, spec := gatewayHarness(t, hub)
	app := dialGateway(t, spec)
	if _, err := app.Write([]byte("POST /v1/chat/completions")); err != nil {
		t.Fatal(err)
	}
	if err := app.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	server := <-hub.served
	request, err := io.ReadAll(server)
	if err != nil || string(request) != "POST /v1/chat/completions" {
		t.Fatalf("hub read %q, %v", request, err)
	}
	if _, err := server.Write([]byte("200 OK")); err != nil {
		t.Fatal(err)
	}
	_ = server.Close()
	response, err := io.ReadAll(app)
	if err != nil || string(response) != "200 OK" {
		t.Fatalf("app read %q, %v", response, err)
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.refs) != 1 || hub.refs[0] != testID {
		t.Fatalf("streams opened for %v", hub.refs)
	}
}

// The server ending the stream ends the app's connection.
func TestGatewayRemoteCloseClosesTheAppConnection(t *testing.T) {
	hub := newFakeHub()
	_, spec := gatewayHarness(t, hub)
	app := dialGateway(t, spec)
	server := <-hub.served
	_ = server.Close()
	_ = app.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(app); err != nil {
		t.Fatalf("app connection did not end cleanly: %v", err)
	}
}

// The app hanging up mid-request reaches the server as the end of the stream.
func TestGatewayLocalCloseEndsTheStream(t *testing.T) {
	hub := newFakeHub()
	_, spec := gatewayHarness(t, hub)
	app := dialGateway(t, spec)
	server := <-hub.served
	_ = app.Close()
	_ = server.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(server); err != nil {
		t.Fatalf("stream did not end: %v", err)
	}
}

// Stopping the instance closes its endpoint and every connection through it.
func TestGatewayConnectionsEndWithTheInstance(t *testing.T) {
	hub := newFakeHub()
	h, spec := gatewayHarness(t, hub)
	app := dialGateway(t, spec)
	server := <-hub.served
	spec.Running = false
	h.m.ApplyUpdate([]proto.AppDesiredState{spec}, nil)
	h.rec.waitState(t, proto.AppStopped, "")
	_ = app.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(app); err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			t.Fatal("app connection outlived its instance")
		}
	}
	_ = server.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(server); err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			t.Fatal("gateway stream outlived its instance")
		}
	}
}

// Without a server connection a gateway connection waits for one, briefly,
// then is closed.
func TestGatewayWithoutConnectionClosesTheAppConnection(t *testing.T) {
	_, spec := gatewayHarness(t, nil)
	app := dialGateway(t, spec)
	_ = app.SetReadDeadline(time.Now().Add(5 * time.Second))
	started := time.Now()
	if _, err := io.ReadAll(app); err != nil {
		t.Fatalf("app connection was not closed: %v", err)
	}
	if waited := time.Since(started); waited < 150*time.Millisecond {
		t.Fatalf("closed after %s without waiting for a connection", waited)
	}
}

func TestGatewayOpenErrorClosesTheAppConnection(t *testing.T) {
	hub := newFakeHub()
	hub.err = errors.New("data lane unavailable")
	_, spec := gatewayHarness(t, hub)
	app := dialGateway(t, spec)
	_ = app.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(app); err != nil {
		t.Fatalf("app connection was not closed: %v", err)
	}
}

func TestGatewayLinkWaitsForABindAndHonoursCancel(t *testing.T) {
	var link gatewayLink
	hub := newFakeHub()
	go func() {
		time.Sleep(30 * time.Millisecond)
		link.set(hub.open)
	}()
	c, err := link.dial(context.Background(), testID, time.Second)
	if err != nil {
		t.Fatalf("dial after a late bind: %v", err)
	}
	_ = c.Close()

	link.set(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := link.dial(ctx, testID, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled dial = %v", err)
	}
	if _, err := link.dial(context.Background(), testID, 20*time.Millisecond); !errors.Is(err, errNotConnected) {
		t.Fatalf("unbound dial = %v", err)
	}
}
