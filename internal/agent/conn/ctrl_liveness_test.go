package conn

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// tcpBlackHole proxies TCP traffic between a client and target until cut is
// toggled true, after which bytes in both directions are dropped silently
// (no FIN, no RST) — modeling a co-located agent's VIP->VIP TCP connection
// after keepalived removes the VIP from its host (GWKS-980).
type tcpBlackHole struct {
	ln     net.Listener
	target string
	cut    atomic.Bool
	mu     sync.Mutex
	conns  []net.Conn
}

func newTCPBlackHole(t *testing.T, target string) *tcpBlackHole {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &tcpBlackHole{ln: ln, target: target}
	t.Cleanup(func() {
		_ = ln.Close()
		b.mu.Lock()
		for _, c := range b.conns {
			_ = c.Close()
		}
		b.mu.Unlock()
	})
	go b.acceptLoop()
	return b
}

func (b *tcpBlackHole) addr() string { return b.ln.Addr().String() }

func (b *tcpBlackHole) acceptLoop() {
	for {
		client, err := b.ln.Accept()
		if err != nil {
			return
		}
		upstream, err := net.Dial("tcp", b.target)
		if err != nil {
			_ = client.Close()
			continue
		}
		b.mu.Lock()
		b.conns = append(b.conns, client, upstream)
		b.mu.Unlock()
		go b.pipe(client, upstream)
		go b.pipe(upstream, client)
	}
}

func (b *tcpBlackHole) pipe(src, dst net.Conn) {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 && !b.cut.Load() {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			if !b.cut.Load() {
				_ = dst.Close()
			}
			return
		}
	}
}

func withShortCtrlLiveness(t *testing.T, interval, timeout time.Duration) {
	t.Helper()
	oldInterval := ctrlLivenessPingInterval.Swap(int64(interval))
	oldTimeout := ctrlLivenessPingTimeout.Swap(int64(timeout))
	t.Cleanup(func() {
		ctrlLivenessPingInterval.Store(oldInterval)
		ctrlLivenessPingTimeout.Store(oldTimeout)
	})
}

func TestCtrlLivenessDefaultsBoundSilentBlackholeUnderFiveSeconds(t *testing.T) {
	interval := time.Duration(ctrlLivenessPingInterval.Load())
	timeout := time.Duration(ctrlLivenessPingTimeout.Load())
	if interval != time.Second || timeout != 3*time.Second {
		t.Fatalf("ctrl liveness defaults = (%s, %s), want (1s, 3s)", interval, timeout)
	}
	if interval+timeout > 4*time.Second {
		t.Fatalf("worst-case ctrl silence detection %s exceeds 4s", interval+timeout)
	}
}

// GWKS-980: when a co-located agent's dedicated lane=ctrl connection is
// silently blackholed after VIP drift (no FIN/RST), watchCtrlLiveness detects
// the unanswered ping and ends Run promptly so the agent reconnects to the
// new VIP holder within seconds instead of waiting 30-45 s for yamux keepalive.
func TestCtrlLivenessDetectsBlackholedControlLanePromptly(t *testing.T) {
	withShortCtrlLiveness(t, 40*time.Millisecond, 120*time.Millisecond)

	srv := &laneTestServer{sessionID: "sess-vip-drift"}
	ts := httptest.NewServer(http.HandlerFunc(srv.handle))
	defer ts.Close()

	hole := newTCPBlackHole(t, ts.Listener.Addr().String())
	registered := make(chan struct{}, 1)
	c := New(Credentials{
		ServerURL: "http://" + hole.addr(),
		NodeUUID:  "node-colocated",
		NodeToken: "tok",
		DataLane:  true,
	}, func(string, string) error {
		select {
		case registered <- struct{}{}:
		default:
		}
		return nil
	}, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	select {
	case <-registered:
	case <-time.After(5 * time.Second):
		t.Fatal("agent never registered")
	}

	// While healthy, multiple ping intervals pass without dropping ctrl.
	select {
	case err := <-done:
		t.Fatalf("healthy ctrl connection ended unexpectedly: %v", err)
	case <-time.After(250 * time.Millisecond):
	}

	// Silently blackhole both directions (no FIN/RST), as on VIP removal for a
	// co-located agent.
	cutAt := time.Now()
	hole.cut.Store(true)

	select {
	case err := <-done:
		if !errors.Is(err, errCtrlLivenessTimeout) {
			t.Fatalf("Run error = %v, want errCtrlLivenessTimeout", err)
		}
		if got := connectionReason(err); got != "timeout" {
			t.Fatalf("connectionReason(err) = %q, want timeout", got)
		}
		if elapsed := time.Since(cutAt); elapsed > 2*time.Second {
			t.Fatalf("blackholed ctrl took %s to end, want < 2s", elapsed.Round(time.Millisecond))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("blackholed lane=ctrl connection did not end via ctrl liveness timeout")
	}
}

// Single-lane connections carry bulk transfers on the same socket as control
// traffic, so they must not run watchCtrlLiveness (they remain governed by
// yamux keepalive).
func TestCtrlLivenessSkippedForSingleLaneConnection(t *testing.T) {
	withShortCtrlLiveness(t, 30*time.Millisecond, 90*time.Millisecond)

	srv := &laneTestServer{sessionID: ""}
	ts := httptest.NewServer(http.HandlerFunc(srv.handle))
	defer ts.Close()

	hole := newTCPBlackHole(t, ts.Listener.Addr().String())
	registered := make(chan struct{}, 1)
	c := New(Credentials{
		ServerURL: "http://" + hole.addr(),
		NodeUUID:  "node-single-lane",
		NodeToken: "tok",
		DataLane:  false,
	}, func(string, string) error {
		select {
		case registered <- struct{}{}:
		default:
		}
		return nil
	}, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	select {
	case <-registered:
	case <-time.After(5 * time.Second):
		t.Fatal("single-lane agent never registered")
	}

	hole.cut.Store(true)
	select {
	case err := <-done:
		t.Fatalf("single-lane connection ended early (%v); watchCtrlLiveness must only run on dedicated lane=ctrl", err)
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("single-lane Run did not exit on cancel")
	}
}
