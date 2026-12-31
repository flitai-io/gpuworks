package portgateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"
)

// database is one container with TCP port 5432, reached at one port.
type database struct {
	mu      sync.Mutex
	refuses error
	addr    string
}

func (d *database) set(err error) { d.mu.Lock(); defer d.mu.Unlock(); d.refuses = err }

func (d *database) Behind(context.Context, int) (Target, error) {
	return Target{Container: "cc-0123456789ab", Port: 5432}, nil
}

func (d *database) Allowed(context.Context, Target) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.refuses
}

func (d *database) Open(ctx context.Context, _ Target) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", d.addr)
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// relayed serves a relay before program and answers how to connect to it.
func relayed(t *testing.T, limits Limits, program func(net.Conn)) (*database, *Relay, func() net.Conn, context.CancelFunc) {
	t.Helper()
	behind, front := listen(t), listen(t)
	go func() {
		for {
			c, err := behind.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); program(c) }()
		}
	}()
	d := &database{addr: behind.Addr().String()}
	r := NewRelay(RelayConfig{Access: d, Limits: limits, Log: slog.New(slog.DiscardHandler)})
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan struct{})
	go func() { defer close(served); _ = r.Serve(ctx, front) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-served:
		case <-time.After(5 * time.Second):
			t.Error("the relay does not stop")
		}
	})
	return d, r, func() net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", front.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		return c
	}, cancel
}

func echo(c net.Conn) { _, _ = io.Copy(c, c) }

func ask(t *testing.T, c net.Conn) {
	t.Helper()
	if _, err := io.WriteString(c, "ping"); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "ping" {
		t.Fatalf("%q %v", got, err)
	}
}

func over(t *testing.T, what string, c net.Conn) {
	t.Helper()
	var timeout net.Error
	if n, err := c.Read(make([]byte, 1)); err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
		t.Errorf("%s: still open: %d %v", what, n, err)
	}
}

func TestARelayPassesOnTheEndOfOneDirection(t *testing.T) {
	// The program answers only once it has heard everything.
	_, _, dial, _ := relayed(t, Limits{}, func(c net.Conn) {
		all, _ := io.ReadAll(c)
		_, _ = c.Write(all)
	})
	c := dial()
	question := make([]byte, 3<<20)
	go func() { _, _ = c.Write(question); _ = c.(*net.TCPConn).CloseWrite() }()
	if got, err := io.ReadAll(c); err != nil || len(got) != len(question) {
		t.Fatalf("%d bytes of %d came back, %v", len(got), len(question), err)
	}
}

func TestAConnectionEndsWithThePort(t *testing.T) {
	d, r, dial, stop := relayed(t, Limits{}, echo)
	c := dial()
	ask(t, c)
	d.set(errors.New("database"))
	r.Recheck(t.Context(), "")
	d.set(nil)
	ask(t, c)
	d.set(ErrNotFound)
	over(t, "one that comes after", dial())
	r.Recheck(t.Context(), "cc-ffffffffffff")
	ask(t, c)
	r.Recheck(t.Context(), "cc-0123456789ab")
	over(t, "the port was taken back", c)

	d.set(nil)
	c = dial()
	ask(t, c)
	stop()
	over(t, "the relay stopped", c)
}

func TestARelayTakesSoManyConnectionsToAContainer(t *testing.T) {
	_, r, dial, _ := relayed(t, Limits{PerContainer: 1}, echo)
	first := dial()
	ask(t, first)
	over(t, "one too many", dial())
	_ = first.Close()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		r.underWay.mu.Lock()
		left := len(r.underWay.of)
		r.underWay.mu.Unlock()
		if left == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the closed connection still counts")
		}
	}
	ask(t, dial())
}
