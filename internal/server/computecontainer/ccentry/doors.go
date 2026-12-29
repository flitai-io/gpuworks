package ccentry

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/portgateway"
	"gpuworks.ai/gpuworks/internal/server/sshgateway"
)

// Config is what the doors need.
type Config struct {
	Addresses Addresses
	// SSHListen are the SSH gateway's addresses.
	SSHListen []string
	// Master is the installation's secret.
	Master     string
	Containers Containers
	Accounts   Accounts
	// Record notes an SSH connection (SSHAccess.Record).
	Record func(ctx context.Context, login auth.Claims, sess sshgateway.Session) (ended func(in, out int64), err error)
	// TLS is the server's own, which the pool's ports serve as well, nil for
	// none.
	TLS func() (*tls.Config, error)
	Bus *bus.Bus
	// Topics say that an account, a key or a tenant changed.
	Topics []string
	Log    *slog.Logger
}

// Doors are the ways into compute containers from outside: the SSH gateway and
// the HTTP ports. A site that configures neither has none, and nothing runs.
type Doors struct {
	Config
	ssh   *sshgateway.Gateway // nil without
	ports *portgateway.Gateway

	mu       sync.Mutex
	unserved map[int]bool // ports of the pool that could not be bound
}

// Unserved are the ports of the pool this server could not listen on.
func (d *Doors) Unserved() []int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Sorted(maps.Keys(d.unserved))
}

func (d *Doors) setUnserved(port int, unserved bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if unserved {
		d.unserved[port] = true
	} else {
		delete(d.unserved, port)
	}
}

// NewDoors makes the doors the configuration asks for. One that cannot be made
// is logged and stays shut.
func NewDoors(c Config) *Doors {
	d := &Doors{Config: c, unserved: map[int]bool{}}
	if len(c.SSHListen) > 0 {
		access := SSHAccess{Containers: c.Containers, Accounts: c.Accounts, Record: c.Record}
		key, err := HostKey(c.Master)
		if err == nil {
			d.ssh, err = sshgateway.New(sshgateway.Config{HostKey: key, Access: access, Begin: access.begin, Log: c.Log})
		}
		if err != nil {
			c.Log.Error("ssh gateway not started", "err", err)
		} else {
			c.Log.Info("ssh gateway for compute containers", "addrs", c.SSHListen, "host_key", ssh.FingerprintSHA256(key.PublicKey()))
		}
	}
	if http := c.Addresses.HTTP; http.Scheme != "" {
		d.ports = portgateway.New(portgateway.Config{Access: PortAccess{Containers: c.Containers, Accounts: c.Accounts},
			Keys: c.Addresses.Keys, Domain: http.Domain, HTTPS: http.Scheme == "https", Log: c.Log})
	}
	return d
}

// Wrap serves the ports that have host names of their own, on the server's own
// addresses, and leaves the rest to next.
func (d *Doors) Wrap(next http.Handler) http.Handler {
	if d.ports == nil {
		return next
	}
	return d.ports.Wrap(next)
}

// Serve listens until ctx ends. An address that cannot be bound is logged and
// tried again: it must not keep the server from serving models.
func (d *Doors) Serve(ctx context.Context) {
	if d.ssh == nil && d.ports == nil {
		return
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { d.follow(ctx) })
	if d.ssh != nil {
		for _, addr := range d.SSHListen {
			wg.Go(func() { d.keepListening(ctx, addr, d.ssh.Serve, func(bool) {}) })
		}
	}
	if d.ports == nil {
		return
	}
	wg.Go(func() { d.ports.Watch(ctx) })
	if pool := d.Addresses.HTTP; pool.First > 0 {
		tlsConfig, err := d.TLS()
		if err != nil {
			d.Log.Error("the ports of compute containers are not served", "err", err)
			return
		}
		srv := &http.Server{Handler: d.ports, TLSConfig: tlsConfig, ReadHeaderTimeout: 30 * time.Second,
			ErrorLog: slog.NewLogLogger(d.Log.Handler(), slog.LevelDebug),
			// Ends upgraded connections, which Close does not.
			BaseContext: func(net.Listener) context.Context { return ctx }}
		wg.Go(func() { <-ctx.Done(); _ = srv.Close() })
		for port := pool.First; port <= pool.Last; port++ {
			wg.Go(func() {
				d.keepListening(ctx, net.JoinHostPort(pool.IP.String(), strconv.Itoa(port)), func(_ context.Context, l net.Listener) error {
					if tlsConfig != nil {
						return srv.ServeTLS(l, "", "")
					}
					return srv.Serve(l)
				}, func(failed bool) { d.setUnserved(port, failed) })
			})
		}
	}
}

// retryListen is how long an address that could not be bound is left alone.
const retryListen = 30 * time.Second

// keepListening serves addr until ctx ends and tells after every try to bind it
// whether that failed.
func (d *Doors) keepListening(ctx context.Context, addr string, serve func(context.Context, net.Listener) error, bound func(failed bool)) {
	for ctx.Err() == nil {
		l, err := net.Listen("tcp", addr)
		bound(err != nil)
		if err == nil {
			err = serve(ctx, l)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			d.Log.Error("a way into compute containers is not served", "addr", addr, "err", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryListen):
		}
	}
}

// follow has open connections checked at once when what they rest on changed.
// The gateways also look by themselves from time to time.
func (d *Doors) follow(ctx context.Context) {
	sub := d.Bus.Subscribe(64, slices.Concat(d.Topics, []string{ccrow.Topic})...)
	defer sub.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.C():
			if !ok {
				return
			}
			container := ""
			if ev.Topic == ccrow.Topic {
				container = ev.Key
			}
			if d.ports != nil {
				d.ports.Recheck(ctx, container)
			}
			if d.ssh != nil && container == "" {
				d.ssh.Recheck()
			}
		}
	}
}

// EntryPool are the ports of the pool, none on a site without.
func (a Addresses) EntryPool() ccrow.PortRange {
	return ccrow.PortRange{First: a.HTTP.First, Last: a.HTTP.Last}
}
