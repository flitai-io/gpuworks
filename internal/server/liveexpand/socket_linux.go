//go:build linux

package liveexpand

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type unixPeerCredServer struct {
	dirFile    *os.File
	socketName string
	listener   net.Listener
	server     *http.Server
	cancelBase context.CancelFunc
	inFlight   sync.WaitGroup
	closeMu    sync.Mutex
	closed     bool
}

// StartPeerCredServer serves handler over a peer-credential-checked Unix
// socket at <dataDir>/<socketName> using /proc/self/fd/<dirfd>/<socketName>
// so arbitrarily long data directory paths (>108 bytes) work reliably.
func StartPeerCredServer(dataDir, socketName string, allowed func(uid uint32) bool, handler http.Handler, writeTimeout time.Duration, log *slog.Logger) (PeerCredServer, error) {
	return StartPeerCredServerContext(context.Background(), dataDir, socketName, allowed, handler, writeTimeout, log)
}

// StartPeerCredServerContext is StartPeerCredServer with a base context for
// incoming requests so server shutdown cancels in-flight handlers immediately
// and Close waits for active handlers to finish before returning.
func StartPeerCredServerContext(baseCtx context.Context, dataDir, socketName string, allowed func(uid uint32) bool, handler http.Handler, writeTimeout time.Duration, log *slog.Logger) (PeerCredServer, error) {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(socketName) == "" || handler == nil {
		return nil, nil
	}
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	if log == nil {
		log = slog.Default()
	}
	if allowed == nil {
		allowed = func(uid uint32) bool { return uid == 0 }
	}
	dirFile, err := os.Open(dataDir)
	if err != nil {
		return nil, fmt.Errorf("open data directory for %s: %w", socketName, err)
	}
	if err := unix.Unlinkat(int(dirFile.Fd()), socketName, 0); err != nil && !errors.Is(err, syscall.ENOENT) {
		_ = dirFile.Close()
		return nil, fmt.Errorf("remove stale %s: %w", socketName, err)
	}
	sockPath := fmt.Sprintf("/proc/self/fd/%d/%s", dirFile.Fd(), socketName)
	rawListener, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = dirFile.Close()
		return nil, fmt.Errorf("listen on %s: %w", socketName, err)
	}
	ul, ok := rawListener.(*net.UnixListener)
	if !ok {
		_ = rawListener.Close()
		_ = dirFile.Close()
		return nil, errors.New("admin socket listener is not a Unix socket")
	}
	ul.SetUnlinkOnClose(false)
	if err := unix.Fchmodat(int(dirFile.Fd()), socketName, 0o600, 0); err != nil {
		_ = ul.Close()
		_ = unix.Unlinkat(int(dirFile.Fd()), socketName, 0)
		_ = dirFile.Close()
		return nil, fmt.Errorf("chmod %s: %w", socketName, err)
	}
	peerListener := &peerCredUnixListener{UnixListener: ul, allowed: allowed}
	if writeTimeout <= 0 {
		writeTimeout = 2 * time.Minute
	}
	reqBaseCtx, cancelBase := context.WithCancel(baseCtx)
	s := &unixPeerCredServer{dirFile: dirFile, socketName: socketName, listener: peerListener, cancelBase: cancelBase}
	trackedHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.closeMu.Lock()
		if s.closed {
			s.closeMu.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		s.inFlight.Add(1)
		s.closeMu.Unlock()
		defer s.inFlight.Done()
		handler.ServeHTTP(w, r)
	})
	srv := &http.Server{
		Handler:           trackedHandler,
		BaseContext:       func(net.Listener) context.Context { return reqBaseCtx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      writeTimeout,
	}
	s.server = srv
	go func() {
		if err := srv.Serve(peerListener); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			log.Warn("admin socket server stopped", "socket", socketName, "err", err)
		}
	}()
	return s, nil
}

func (s *unixPeerCredServer) Close() error {
	if s == nil {
		return nil
	}
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		return nil
	}
	s.closed = true
	s.closeMu.Unlock()
	if s.cancelBase != nil {
		s.cancelBase()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := s.server.Shutdown(shutdownCtx)
	if err != nil {
		err = errors.Join(err, s.server.Close())
	}
	s.inFlight.Wait()
	if unlinkErr := unix.Unlinkat(int(s.dirFile.Fd()), s.socketName, 0); unlinkErr != nil && !errors.Is(unlinkErr, syscall.ENOENT) {
		err = errors.Join(err, unlinkErr)
	}
	err = errors.Join(err, s.dirFile.Close())
	runtime.KeepAlive(s.dirFile)
	return err
}

type peerCredUnixListener struct {
	*net.UnixListener
	allowed func(uid uint32) bool
}

func (l *peerCredUnixListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		uid, credErr := unixPeerUID(conn)
		if credErr != nil || !l.allowed(uid) {
			_ = conn.Close()
			continue
		}
		return conn, nil
	}
}

func unixPeerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var optErr error
	if ctrlErr := raw.Control(func(fd uintptr) {
		cred, optErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); ctrlErr != nil {
		return 0, ctrlErr
	}
	if optErr != nil {
		return 0, optErr
	}
	return cred.Uid, nil
}

// ListenTCPFreebind binds addr on TCP, enabling IP_FREEBIND / IPV6_FREEBIND so
// a specific virtual IP address can be bound live before keepalived attaches
// the VIP to a network interface.
func ListenTCPFreebind(ctx context.Context, addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid console listener address %q: %w", addr, err)
	}
	ip := net.ParseIP(host)
	lc := net.ListenConfig{}
	if ip != nil && !ip.IsUnspecified() {
		lc.Control = func(network, _ string, raw syscall.RawConn) error {
			var sockErr error
			if ctrlErr := raw.Control(func(fd uintptr) {
				if strings.HasPrefix(network, "tcp6") {
					sockErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_FREEBIND, 1)
				} else {
					sockErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_FREEBIND, 1)
				}
			}); ctrlErr != nil {
				return ctrlErr
			}
			return sockErr
		}
	}
	return lc.Listen(ctx, "tcp", addr)
}

// ServeLiveListener binds addr with IP_FREEBIND, wraps the raw listener via
// wrap (if non-nil), registers it via attach (returning done,true or nil,false
// if stopping; callers that track the goroutine in a WaitGroup MUST call
// wg.Add(1) inside attach while holding their shutdown mutex so Add never races
// Wait), and serves it on srv in a tracked goroutine.
func ServeLiveListener(ctx context.Context, addr string, srv *http.Server, wrap func(net.Listener) net.Listener, attach func(net.Listener) (done func(), ok bool), isTLS func(net.Listener) bool, failed chan<- error, log *slog.Logger) (string, error) {
	if srv == nil {
		return "", errors.New("HTTP server is not running")
	}
	raw, err := ListenTCPFreebind(ctx, addr)
	if err != nil {
		return "", fmt.Errorf("bind live console listener %s: %w", addr, err)
	}
	ln := raw
	if wrap != nil {
		ln = wrap(raw)
	}
	done, ok := attach(ln)
	if !ok {
		_ = ln.Close()
		return "", errors.New("server is stopping")
	}
	go func() {
		if done != nil {
			defer done()
		}
		if log != nil {
			log.Info("live console listener bound", "addr", ln.Addr().String())
		}
		var err error
		if srv.TLSConfig != nil && (isTLS == nil || isTLS(ln)) {
			err = srv.ServeTLS(ln, "", "")
		} else {
			err = srv.Serve(ln)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) && failed != nil {
			select {
			case failed <- err:
			default:
			}
		}
	}()
	return ln.Addr().String(), nil
}

// ListenerCovers reports whether an already-bound listener address (such as
// "0.0.0.0:8800", "[::]:8800", or "10.0.0.100:8800") already accepts traffic
// for target (such as "10.0.0.100:8800").
func ListenerCovers(existing, target string) bool {
	eHost, ePort, errE := net.SplitHostPort(existing)
	tHost, tPort, errT := net.SplitHostPort(target)
	if errE != nil || errT != nil || ePort != tPort {
		return false
	}
	if eHost == "" {
		return true
	}
	eIP := net.ParseIP(eHost)
	tIP := net.ParseIP(tHost)
	if eIP != nil && eIP.IsUnspecified() {
		if tIP == nil {
			return true
		}
		// IPv6 wildcard [::] covers IPv4 on dual-stack Linux sockets as well as IPv6;
		// IPv4 wildcard 0.0.0.0 covers IPv4 targets.
		if eIP.To4() == nil {
			return true
		}
		return tIP.To4() != nil
	}
	if eIP != nil && tIP != nil {
		return eIP.Equal(tIP)
	}
	return strings.EqualFold(eHost, tHost)
}
