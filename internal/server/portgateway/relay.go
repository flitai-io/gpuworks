package portgateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"
)

// openWithin bounds how long a connection waits for its container.
const openWithin = 20 * time.Second

// TCPAccess answers for the TCP ports of the containers, anew each time.
type TCPAccess interface {
	Entry
	// Allowed is nil while t, a declared TCP port of a running container, is
	// open to everybody, else ErrNotFound.
	Allowed(ctx context.Context, t Target) error
}

// RelayConfig is what a Relay needs.
type RelayConfig struct {
	Access TCPAccess
	Limits
	Log *slog.Logger
}

// Relay passes the connections made to a pool of ports on to the TCP ports of
// the containers that hold them. It asks nobody who they are: a TCP connection
// does not say.
type Relay struct {
	cfg      RelayConfig
	underWay underWay
}

// NewRelay returns a relay.
func NewRelay(cfg RelayConfig) *Relay {
	cfg.Limits = cfg.Limits.orDefaults()
	return &Relay{cfg: cfg, underWay: newUnderWay(cfg.PerContainer)}
}

// Watch re-checks the connections from time to time until ctx ends.
func (r *Relay) Watch(ctx context.Context) { watch(ctx, r.cfg.RecheckEvery, r.Recheck) }

// Recheck ends the connections that would not be let in now: those to
// container, or all for "".
func (r *Relay) Recheck(ctx context.Context, container string) {
	r.underWay.recheck(container, func(t Target, _ pass) error { return r.cfg.Access.Allowed(ctx, t) })
}

// Serve passes on the connections l accepts until ctx ends or l fails. It
// returns when all of them are over.
func (r *Relay) Serve(ctx context.Context, l net.Listener) error {
	var open sync.WaitGroup
	defer open.Wait()
	defer context.AfterFunc(ctx, func() { _ = l.Close() })()
	for {
		conn, err := l.Accept()
		switch {
		case ctx.Err() != nil:
			if err == nil {
				_ = conn.Close()
			}
			return ctx.Err()
		case errors.Is(err, net.ErrClosed):
			return err
		case err != nil:
			// Out of file descriptors, or the peer hung up already.
			r.cfg.Log.Warn("container port: a connection was not accepted", "addr", l.Addr().String(), "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		open.Go(func() { r.pass(ctx, conn) })
	}
}

// pass joins from to the container port behind the port it came to.
func (r *Relay) pass(ctx context.Context, from net.Conn) {
	defer from.Close()
	local, _ := from.LocalAddr().(*net.TCPAddr)
	if local == nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	opening, opened := context.WithTimeout(ctx, openWithin)
	defer opened()
	t, err := r.cfg.Access.Behind(opening, local.Port)
	if err == nil {
		err = r.cfg.Access.Allowed(opening, t)
	}
	if errors.Is(err, ErrNotFound) {
		return
	}
	v := &visit{target: t, cancel: cancel}
	var to net.Conn
	if err == nil {
		if !r.underWay.begin(v) {
			r.cfg.Log.Info("container port: too many connections", "container", t.Container, "port", t.Port)
			return
		}
		defer r.underWay.end(v)
		to, err = r.cfg.Access.Open(opening, t)
	}
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, ErrNothingListens) {
			r.cfg.Log.Info("container port: not reached", "container", t.Container, "port", t.Port, "err", err)
		}
		return
	}
	defer to.Close()
	opened()
	join(ctx, from, to)
}

// join copies both ways until both are over, one fails or ctx ends. The end of
// one direction is passed on as such: a client may still wait for the answer.
func join(ctx context.Context, a, b net.Conn) {
	hangUp := func() { _ = a.Close(); _ = b.Close() }
	defer context.AfterFunc(ctx, hangUp)()
	var both sync.WaitGroup
	one := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if half, ok := dst.(interface{ CloseWrite() error }); err == nil && ok && half.CloseWrite() == nil {
			return
		}
		hangUp()
	}
	both.Go(func() { one(a, b) })
	both.Go(func() { one(b, a) })
	both.Wait()
}
