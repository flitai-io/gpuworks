//go:build !linux

package liveexpand

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
)

// StartPeerCredServer is only supported on Linux.
func StartPeerCredServer(string, string, func(uint32) bool, http.Handler, time.Duration, *slog.Logger) (PeerCredServer, error) {
	return nil, ErrUnavailable
}

// StartPeerCredServerContext is only supported on Linux.
func StartPeerCredServerContext(context.Context, string, string, func(uint32) bool, http.Handler, time.Duration, *slog.Logger) (PeerCredServer, error) {
	return nil, ErrUnavailable
}

// ListenTCPFreebind falls back to standard net.Listen on non-Linux platforms.
func ListenTCPFreebind(ctx context.Context, addr string) (net.Listener, error) {
	var lc net.ListenConfig
	return lc.Listen(ctx, "tcp", addr)
}

// ServeLiveListener is only supported on Linux.
func ServeLiveListener(context.Context, string, *http.Server, func(net.Listener) net.Listener, func(net.Listener) (func(), bool), func(net.Listener) bool, chan<- error, *slog.Logger) (string, error) {
	return "", ErrUnavailable
}

// ListenerCovers reports whether an already-bound listener address covers target.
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
