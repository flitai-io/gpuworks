package sshgateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// site is the accounts, keys and containers a gateway asks about.
type site struct {
	mu      sync.Mutex
	keys    map[string]uint // fingerprint -> account
	owners  map[string]uint // container -> account
	stopped map[string]bool // containers not running
	backend func() (net.Conn, error)
	fail    error
}

func (s *site) KeyKnown(_ context.Context, fp string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.keys[fp]
	return ok, s.fail
}

func (s *site) Authorize(_ context.Context, fp, container string) (Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return Grant{}, s.fail
	}
	user, ok := s.keys[fp]
	if owner, exists := s.owners[container]; !ok || !exists || owner != user {
		return Grant{}, ErrDenied
	}
	if s.stopped[container] {
		return Grant{}, ErrNotRunning
	}
	return Grant{UserID: user}, nil
}

func (s *site) Open(context.Context, string) (net.Conn, error) { return s.backend() }

func (s *site) change(f func()) { s.mu.Lock(); f(); s.mu.Unlock() }

func signer(t *testing.T) ssh.Signer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// echo is a container's port that sends back what it gets.
func echo(t *testing.T) func() (net.Conn, error) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); _ = c.Close() }()
		}
	}()
	return func() (net.Conn, error) { return net.Dial("tcp", l.Addr().String()) }
}

// endedSession is a recorded connection and what went through it.
type endedSession struct {
	Session
	BytesIn, BytesOut int64
}

type fixture struct {
	g     *Gateway
	addr  string
	site  *site
	alice ssh.Signer
	ended chan endedSession
}

func start(t *testing.T, limits Limits) fixture {
	t.Helper()
	alice := signer(t)
	s := &site{keys: map[string]uint{ssh.FingerprintSHA256(alice.PublicKey()): 7}, owners: map[string]uint{"cc-alice": 7, "cc-bob": 8},
		stopped: map[string]bool{}, backend: echo(t)}
	ended := make(chan endedSession, 16)
	g, err := New(Config{HostKey: signer(t), Access: s, Limits: limits, Begin: func(_ context.Context, e Session) (func(int64, int64), error) {
		return func(in, out int64) { ended <- endedSession{e, in, out} }, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- g.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Serve did not end")
		}
	})
	return fixture{g, l.Addr().String(), s, alice, ended}
}

func dial(t *testing.T, addr string, key ssh.Signer) (*ssh.Client, error) {
	t.Helper()
	c, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "gw", Auth: []ssh.AuthMethod{ssh.PublicKeys(key)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second})
	if err == nil {
		t.Cleanup(func() { _ = c.Close() })
	}
	return c, err
}

func mustDial(t *testing.T, f fixture) *ssh.Client {
	t.Helper()
	c, err := dial(t, f.addr, f.alice)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func roundTrip(t *testing.T, c net.Conn, text string) {
	t.Helper()
	if _, err := io.WriteString(c, text); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(text))
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != text {
		t.Fatalf("got %q, %v", buf, err)
	}
}

func closed(t *testing.T, c net.Conn) {
	t.Helper()
	done := make(chan struct{})
	go func() { _, _ = c.Read(make([]byte, 1)); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection stayed open")
	}
}

func TestForwardsToTheAccountsContainerAndRecordsIt(t *testing.T) {
	f := start(t, Limits{})
	c, err := mustDial(t, f).Dial("tcp", "cc-alice:22")
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, c, strings.Repeat("x", 100_000))
	_ = c.Close()
	select {
	case e := <-f.ended:
		if e.Container != "cc-alice" || e.UserID != 7 || e.BytesIn != 100_000 || e.BytesOut != 100_000 || e.RemoteAddr == "" {
			t.Fatalf("session %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the session was not recorded")
	}
}

func TestRefusesEverythingElse(t *testing.T) {
	f := start(t, Limits{})
	f.site.change(func() { f.site.owners["cc-off"], f.site.stopped["cc-off"] = 7, true })
	if _, err := dial(t, f.addr, signer(t)); err == nil {
		t.Fatal("an unregistered key was accepted")
	}
	c := mustDial(t, f)
	other, otherErr := "", ""
	for target, want := range map[string]string{"cc-bob:22": "no such container", "cc-none:22": "no such container",
		"cc-off:22": "not running", "cc-alice:8888": "only a container's SSH port", "127.0.0.1:22": "no such container"} {
		_, err := c.Dial("tcp", target)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", target, err)
			continue
		}
		if target == "cc-bob:22" {
			other = err.Error()
		}
		if target == "cc-none:22" {
			otherErr = err.Error()
		}
	}
	if other != otherErr {
		t.Errorf("another account's container is told from a missing one: %q, %q", other, otherErr)
	}
	if _, err := c.NewSession(); err == nil {
		t.Error("a shell was opened")
	}
	if _, err := c.Listen("tcp", "127.0.0.1:0"); err == nil {
		t.Error("remote forwarding was accepted")
	}
}

func TestRevocationClosesOpenConnections(t *testing.T) {
	t.Run("key", func(t *testing.T) {
		f := start(t, Limits{RecheckEvery: time.Hour})
		c, err := mustDial(t, f).Dial("tcp", "cc-alice:22")
		if err != nil {
			t.Fatal(err)
		}
		roundTrip(t, c, "before")
		f.site.change(func() { clear(f.site.keys) })
		f.g.Recheck()
		closed(t, c)
	})
	t.Run("container, on the timer", func(t *testing.T) {
		f := start(t, Limits{RecheckEvery: 20 * time.Millisecond})
		client := mustDial(t, f)
		c, err := client.Dial("tcp", "cc-alice:22")
		if err != nil {
			t.Fatal(err)
		}
		f.site.change(func() { f.site.owners["cc-alice"] = 8 })
		closed(t, c)
	})
	t.Run("while the connection is being opened", func(t *testing.T) {
		f := start(t, Limits{RecheckEvery: time.Hour})
		client := mustDial(t, f)
		opening, backend := make(chan struct{}), f.site.backend
		proceed := make(chan struct{})
		f.site.change(func() {
			f.site.backend = func() (net.Conn, error) { close(opening); <-proceed; return backend() }
		})
		dialled := make(chan net.Conn, 1)
		go func() {
			c, err := client.Dial("tcp", "cc-alice:22")
			if err != nil {
				c = nil
			}
			dialled <- c
		}()
		<-opening
		f.site.change(func() { f.site.stopped["cc-alice"] = true })
		f.g.Recheck()
		// The gateway takes the check up on its own time; the dial goes on
		// only after it was carried out.
		time.Sleep(200 * time.Millisecond)
		close(proceed)
		if c := <-dialled; c != nil {
			closed(t, c)
		}
	})
	t.Run("a failing check closes nothing", func(t *testing.T) {
		f := start(t, Limits{RecheckEvery: 10 * time.Millisecond})
		c, err := mustDial(t, f).Dial("tcp", "cc-alice:22")
		if err != nil {
			t.Fatal(err)
		}
		f.site.change(func() { f.site.fail = errors.New("database is busy") })
		time.Sleep(100 * time.Millisecond)
		roundTrip(t, c, "still open")
	})
}

func TestLimits(t *testing.T) {
	t.Run("per container, freed on close", func(t *testing.T) {
		f := start(t, Limits{PerContainer: 1})
		client := mustDial(t, f)
		first, err := client.Dial("tcp", "cc-alice:22")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mustDial(t, f).Dial("tcp", "cc-alice:22"); err == nil {
			t.Fatal("the limit was not applied")
		}
		_ = first.Close()
		<-f.ended
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err = client.Dial("tcp", "cc-alice:22"); err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the slot was not freed: %v", err)
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
	t.Run("idle", func(t *testing.T) {
		f := start(t, Limits{IdleTimeout: 50 * time.Millisecond})
		c, err := mustDial(t, f).Dial("tcp", "cc-alice:22")
		if err != nil {
			t.Fatal(err)
		}
		closed(t, c)
	})
	t.Run("unauthenticated connections", func(t *testing.T) {
		f := start(t, Limits{MaxPendingPerIP: 1, HandshakeTimeout: 200 * time.Millisecond})
		silent, err := net.Dial("tcp", f.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = silent.Close() }()
		if _, err := io.ReadFull(silent, make([]byte, 4)); err != nil {
			t.Fatal(err)
		}
		if _, err := dial(t, f.addr, f.alice); err == nil {
			t.Fatal("a second pending connection was accepted")
		}
		time.Sleep(400 * time.Millisecond)
		if _, err := dial(t, f.addr, f.alice); err != nil {
			t.Fatalf("the handshake timeout did not free the slot: %v", err)
		}
	})
}

func TestContainerThatDoesNotAnswer(t *testing.T) {
	f := start(t, Limits{})
	f.site.backend = func() (net.Conn, error) { return nil, errors.New("connection refused") }
	_, err := mustDial(t, f).Dial("tcp", "cc-alice:22")
	if err == nil || !strings.Contains(err.Error(), "does not answer") {
		t.Fatalf("err = %v", err)
	}
}
