// Package sshgateway is the SSH jump host in front of the compute containers
// (ADR 0173): one port for every container. It authenticates an account by a
// public key the account registered and forwards a direct-tcpip channel to the
// SSH port of a container that account may reach. The user's SSH session runs
// through that channel and ends in the container's own sshd: the gateway never
// sees its content. It gives no shell, no command, no other forwarding.
package sshgateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// Defaults of Limits.
const (
	defaultHandshakeTimeout = 15 * time.Second
	defaultMaxPending       = 256
	defaultMaxPendingPerIP  = 16
	defaultPerContainer     = 32
	defaultIdleTimeout      = 30 * time.Minute
	defaultRecheckEvery     = 30 * time.Second
	defaultMaxChannels      = 16
	openTimeout             = 15 * time.Second
	copyBuffer              = 32 << 10
	fingerprintExtension    = "gpuworks-key"
)

// Limits bound what clients can take. Zero fields take the defaults.
type Limits struct {
	HandshakeTimeout time.Duration
	// MaxPending and MaxPendingPerIP cap connections not authenticated yet.
	MaxPending, MaxPendingPerIP int
	// PerContainer caps the forwarded connections to one container.
	PerContainer int
	// MaxChannels caps the forwarded connections of one SSH connection.
	MaxChannels int
	IdleTimeout time.Duration
	// RecheckEvery is how often an open connection's key and access are
	// looked at again: what bounds a revocation made on another member.
	RecheckEvery time.Duration
}

func (l Limits) withDefaults() Limits {
	set := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	dur := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	dur(&l.HandshakeTimeout, defaultHandshakeTimeout)
	dur(&l.IdleTimeout, defaultIdleTimeout)
	dur(&l.RecheckEvery, defaultRecheckEvery)
	set(&l.MaxPending, defaultMaxPending)
	set(&l.MaxPendingPerIP, defaultMaxPendingPerIP)
	set(&l.PerContainer, defaultPerContainer)
	set(&l.MaxChannels, defaultMaxChannels)
	return l
}

// Grant is an account's permission to reach one container's SSH port.
type Grant struct {
	UserID uint
}

// Refusals of Access.
var (
	// ErrDenied: no such container, or none of the key's accounts may reach
	// it. The two are not told apart.
	ErrDenied = errors.New("no such container for this key")
	// ErrKeyNotGiven: an account of the key may reach the container, which was
	// not given this key.
	ErrKeyNotGiven = errors.New("this key was not added to the container")
	// ErrNotRunning: the container is not running.
	ErrNotRunning = errors.New("the container is not running")
)

// refused tells a refusal from a question that could not be answered.
func refused(err error) bool {
	return errors.Is(err, ErrDenied) || errors.Is(err, ErrKeyNotGiven) || errors.Is(err, ErrNotRunning)
}

// Access answers who may connect. Every answer is read anew: a disabled
// account or a removed key is refused from the next question on.
type Access interface {
	// KeyKnown reports whether an enabled account registered the key with
	// this SHA-256 fingerprint.
	KeyKnown(ctx context.Context, fingerprint string) (bool, error)
	// Authorize lets the key reach the container, on behalf of one of the
	// accounts that registered it, or refuses
	// (ErrDenied, ErrKeyNotGiven, ErrNotRunning).
	Authorize(ctx context.Context, fingerprint, container string) (Grant, error)
	// Open connects to the container's SSH port.
	Open(ctx context.Context, container string) (net.Conn, error)
}

// Session is one forwarded connection.
type Session struct {
	Container   string
	UserID      uint
	Fingerprint string
	RemoteAddr  string
}

// Config is what a Gateway needs.
type Config struct {
	HostKey ssh.Signer
	Access  Access
	Limits  Limits
	// Begin records a connection about to be forwarded, which is refused when
	// that fails. ended is told what went to the container and came from it.
	Begin func(context.Context, Session) (ended func(bytesIn, bytesOut int64), err error)
	Log   *slog.Logger
}

// Gateway serves SSH connections.
type Gateway struct {
	cfg    Config
	limits Limits
	server *ssh.ServerConfig

	mu           sync.Mutex
	pending      int
	pendingByIP  map[string]int
	perContainer map[string]int
	conns        map[*connection]struct{}
}

// New returns a gateway.
func New(cfg Config) (*Gateway, error) {
	if cfg.HostKey == nil || cfg.Access == nil {
		return nil, errors.New("ssh gateway: a host key and an access check are required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	g := &Gateway{cfg: cfg, limits: cfg.Limits.withDefaults(), pendingByIP: map[string]int{},
		perContainer: map[string]int{}, conns: map[*connection]struct{}{}}
	g.server = &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-GPUWorks",
		MaxAuthTries:  10, // a client offers every key of its agent
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			ctx, cancel := context.WithTimeout(context.Background(), g.limits.HandshakeTimeout)
			defer cancel()
			fingerprint := sshkeys.Fingerprint(key)
			known, err := cfg.Access.KeyKnown(ctx, fingerprint)
			if err != nil {
				cfg.Log.Warn("ssh gateway: key lookup failed", "err", err)
				return nil, errors.New("key lookup failed")
			}
			if !known {
				return nil, errors.New("unknown public key")
			}
			return &ssh.Permissions{Extensions: map[string]string{fingerprintExtension: fingerprint}}, nil
		},
	}
	g.server.AddHostKey(cfg.HostKey)
	return g, nil
}

// Serve accepts connections on l until ctx ends or l fails, then closes the
// open ones and waits for them.
func (g *Gateway) Serve(ctx context.Context, l net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stop()
	delay := time.Duration(0)
	for {
		nc, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			// Out of descriptors and the like: wait, do not spin.
			delay = min(max(2*delay, 10*time.Millisecond), time.Second)
			g.cfg.Log.Warn("ssh gateway: accept failed", "err", err)
			select {
			case <-time.After(delay):
			case <-ctx.Done():
			}
			continue
		}
		delay = 0
		ip := remoteIP(nc)
		if !g.admit(ip) {
			_ = nc.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			g.handle(ctx, nc, ip)
		}()
	}
}

// Recheck looks at every open connection's access now: call it when an
// account, a key or a container changed.
func (g *Gateway) Recheck() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for c := range g.conns {
		select {
		case c.recheck <- struct{}{}:
		default:
		}
	}
}

func remoteIP(nc net.Conn) string {
	host, _, err := net.SplitHostPort(nc.RemoteAddr().String())
	if err != nil {
		return nc.RemoteAddr().String()
	}
	return host
}

func (g *Gateway) admit(ip string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending >= g.limits.MaxPending || g.pendingByIP[ip] >= g.limits.MaxPendingPerIP {
		return false
	}
	g.pending++
	g.pendingByIP[ip]++
	return true
}

func (g *Gateway) admitted(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pending--
	if g.pendingByIP[ip]--; g.pendingByIP[ip] <= 0 {
		delete(g.pendingByIP, ip)
	}
}

// connection is one authenticated SSH connection.
type connection struct {
	g           *Gateway
	fingerprint string
	remote      string
	recheck     chan struct{}

	mu       sync.Mutex
	forwards map[*forward]struct{}
}

// forward is one forwarded connection.
type forward struct {
	container string
	// revoke ends the forward, also while it is still being opened.
	revoke context.CancelFunc
}

func (g *Gateway) handle(ctx context.Context, nc net.Conn, ip string) {
	defer func() { _ = nc.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = nc.Close() })
	defer stop()
	_ = nc.SetDeadline(time.Now().Add(g.limits.HandshakeTimeout))
	sc, channels, requests, err := ssh.NewServerConn(nc, g.server)
	g.admitted(ip)
	if err != nil {
		return // a scanner, or a key nobody registered
	}
	_ = nc.SetDeadline(time.Time{})
	c := &connection{g: g, fingerprint: sc.Permissions.Extensions[fingerprintExtension], remote: nc.RemoteAddr().String(),
		recheck: make(chan struct{}, 1), forwards: map[*forward]struct{}{}}
	g.mu.Lock()
	g.conns[c] = struct{}{}
	g.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		_ = nc.Close()
		wg.Wait()
		g.mu.Lock()
		delete(g.conns, c)
		g.mu.Unlock()
	}()
	// Keepalives are answered (refused, which counts as an answer); remote
	// forwarding is refused the same way.
	go ssh.DiscardRequests(requests)
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.watch(ctx, func() { _ = nc.Close() })
	}()
	for nch := range channels {
		if nch.ChannelType() != "direct-tcpip" {
			_ = nch.Reject(ssh.UnknownChannelType, "this gateway only forwards to a container: ssh -J <gateway> <user>@<container id>")
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.forward(ctx, nch)
		}()
	}
}

// watch closes what is no longer allowed: the whole connection once no
// enabled account has the key, a forward once its container may not be
// reached. A check that cannot be answered closes nothing.
func (c *connection) watch(ctx context.Context, closeConn func()) {
	ticker := time.NewTicker(c.g.limits.RecheckEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-c.recheck:
		}
		if known, err := c.g.cfg.Access.KeyKnown(ctx, c.fingerprint); err == nil && !known {
			closeConn()
			return
		}
		c.mu.Lock()
		open := make([]*forward, 0, len(c.forwards))
		for f := range c.forwards {
			open = append(open, f)
		}
		c.mu.Unlock()
		for _, f := range open {
			if _, err := c.g.cfg.Access.Authorize(ctx, c.fingerprint, f.container); refused(err) {
				f.revoke()
			}
		}
	}
}

// directTCPIP is the payload of a direct-tcpip channel (RFC 4254, 7.2).
type directTCPIP struct {
	Host       string
	Port       uint32
	OriginHost string
	OriginPort uint32
}

// ContainerPort is the only port a client may ask for: the one every SSH client
// asks for by itself. It stands for the container's SSH server, wherever that
// listens.
const ContainerPort = 22

func (c *connection) forward(ctx context.Context, nch ssh.NewChannel) {
	var target directTCPIP
	if err := ssh.Unmarshal(nch.ExtraData(), &target); err != nil {
		_ = nch.Reject(ssh.ConnectionFailed, "malformed forwarding request")
		return
	}
	if target.Port != ContainerPort {
		_ = nch.Reject(ssh.Prohibited, "only a container's SSH port (22) is forwarded")
		return
	}
	ctx, revoke := context.WithCancel(ctx)
	defer revoke()
	openCtx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	grant, err := c.g.cfg.Access.Authorize(openCtx, c.fingerprint, target.Host)
	switch {
	case refused(err):
		_ = nch.Reject(ssh.Prohibited, err.Error())
		return
	case err != nil:
		c.g.cfg.Log.Warn("ssh gateway: access check failed", "container", target.Host, "err", err)
		_ = nch.Reject(ssh.ConnectionFailed, "the access check failed; try again")
		return
	}
	f := &forward{container: target.Host, revoke: revoke}
	if !c.reserve(f) {
		_ = nch.Reject(ssh.ResourceShortage, "too many open connections")
		return
	}
	defer c.release(f)
	upstream, err := c.g.cfg.Access.Open(openCtx, target.Host)
	if err != nil {
		c.g.cfg.Log.Info("ssh gateway: container not reached", "container", target.Host, "err", err)
		_ = nch.Reject(ssh.ConnectionFailed, "the container's SSH service does not answer")
		return
	}
	ended := func(_, _ int64) {}
	if c.g.cfg.Begin != nil {
		ended, err = c.g.cfg.Begin(openCtx, Session{Container: target.Host, UserID: grant.UserID, Fingerprint: c.fingerprint, RemoteAddr: c.remote})
		if err != nil {
			c.g.cfg.Log.Error("ssh gateway: session not recorded", "container", target.Host, "err", err)
			_ = upstream.Close()
			_ = nch.Reject(ssh.ConnectionFailed, "the session could not be recorded; try again")
			return
		}
	}
	ch, requests, err := nch.Accept()
	if err != nil {
		_ = upstream.Close()
		ended(0, 0)
		return
	}
	go ssh.DiscardRequests(requests)
	var once sync.Once
	closeBoth := func() {
		once.Do(func() {
			_ = ch.Close()
			_ = upstream.Close()
		})
	}
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	in, out := relay(ch, upstream, c.g.limits.IdleTimeout, closeBoth)
	closeBoth()
	ended(in, out)
}

// reserve counts a forward against the connection's and the container's
// limits.
func (c *connection) reserve(f *forward) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.forwards) >= c.g.limits.MaxChannels {
		return false
	}
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	if c.g.perContainer[f.container] >= c.g.limits.PerContainer {
		return false
	}
	c.g.perContainer[f.container]++
	c.forwards[f] = struct{}{}
	return true
}

func (c *connection) release(f *forward) {
	c.mu.Lock()
	delete(c.forwards, f)
	c.mu.Unlock()
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	if c.g.perContainer[f.container]--; c.g.perContainer[f.container] <= 0 {
		delete(c.g.perContainer, f.container)
	}
}

// relay copies both ways until both directions ended or nothing moved for
// idle. An end of input is passed on as one, not as a close.
func relay(ch ssh.Channel, upstream net.Conn, idle time.Duration, closeBoth func()) (in, out int64) {
	timer := time.AfterFunc(idle, closeBoth)
	defer timer.Stop()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		in = copyTouching(upstream, ch, timer, idle)
		if half, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		} else {
			closeBoth()
		}
	}()
	go func() {
		defer wg.Done()
		out = copyTouching(ch, upstream, timer, idle)
		_ = ch.CloseWrite()
		// The container's sshd ended the session: nothing more to carry.
		closeBoth()
	}()
	wg.Wait()
	return in, out
}

func copyTouching(dst io.Writer, src io.Reader, timer *time.Timer, idle time.Duration) int64 {
	var total int64
	buf := make([]byte, copyBuffer)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			timer.Reset(idle)
			written, werr := dst.Write(buf[:n])
			total += int64(written)
			if werr != nil {
				return total
			}
		}
		if err != nil {
			return total
		}
	}
}
