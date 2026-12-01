package appentry

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

// Serve opens every entry address (apps_listen, one IP:port each) and serves
// the entry on them until ctx ends; with tlsConfig every one serves TLS (the
// console frames the entry, and an https console cannot frame an http
// page). It opens all or none: an entry serving some of its ports would
// leave instances unreachable without saying so. Upgraded connections are
// closed with the rest when ctx ends.
func (s *Service) Serve(ctx context.Context, addrs []string, tlsConfig *tls.Config) error {
	if len(addrs) == 0 {
		return nil
	}
	var lns []net.Listener
	for _, addr := range addrs {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			for _, l := range lns {
				_ = l.Close()
			}
			return fmt.Errorf("app entry: listen on %s: %w", addr, err)
		}
		lns = append(lns, ln)
	}
	conns := &connSet{conns: map[*trackedConn]struct{}{}}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 30 * time.Second,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	if tlsConfig != nil {
		// A copy: each server's HTTP/2 setup edits its own.
		srv.TLSConfig = tlsConfig.Clone()
	}
	for i, ln := range lns {
		lns[i] = trackingListener{Listener: ln, set: conns}
	}
	errc := make(chan error, len(lns))
	var wg sync.WaitGroup
	for _, ln := range lns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.log.Info("app entry listening", "addr", ln.Addr().String())
			var err error
			if tlsConfig != nil {
				err = srv.ServeTLS(ln, "", "")
			} else {
				err = srv.Serve(ln)
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	_ = srv.Close()
	conns.closeAll()
	wg.Wait()
	return err
}

// connSet holds the entry's open connections, upgraded ones included: the
// server's Close does not close a connection after its upgrade. Each
// connection leaves the set when it is closed, whoever closes it.
type connSet struct {
	mu    sync.Mutex
	conns map[*trackedConn]struct{}
}

// trackingListener adds every accepted connection to its set.
type trackingListener struct {
	net.Listener
	set *connSet
}

func (l trackingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tc := &trackedConn{Conn: c, set: l.set}
	l.set.mu.Lock()
	l.set.conns[tc] = struct{}{}
	l.set.mu.Unlock()
	return tc, nil
}

type trackedConn struct {
	net.Conn
	set  *connSet
	once sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() {
		c.set.mu.Lock()
		delete(c.set.conns, c)
		c.set.mu.Unlock()
	})
	return c.Conn.Close()
}

func (c *connSet) closeAll() {
	c.mu.Lock()
	open := make([]*trackedConn, 0, len(c.conns))
	for conn := range c.conns {
		open = append(open, conn)
	}
	c.mu.Unlock()
	for _, conn := range open {
		_ = conn.Close()
	}
}
