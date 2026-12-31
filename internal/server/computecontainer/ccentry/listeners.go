package ccentry

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"syscall"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// retryListen is how long an address that could not be bound is left alone.
const retryListen = 30 * time.Second

// listeners are the addresses of one door, and which could be bound.
type listeners struct {
	log *slog.Logger

	mu    sync.Mutex
	bound map[string]error // by address, nil for a bound one
}

// keep serves addr until ctx ends. An address that cannot be bound is logged
// and tried again: it must not keep the server from serving models.
func (l *listeners) keep(ctx context.Context, addr string, serve func(net.Listener) error) {
	for ctx.Err() == nil {
		listener, err := net.Listen("tcp", addr)
		l.tried(addr, err)
		if err == nil {
			err = serve(listener)
		}
		if ctx.Err() == nil && err != nil && !errors.Is(err, http.ErrServerClosed) {
			l.log.Error("a way into compute containers is not served", "addr", addr, "err", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryListen):
		}
	}
}

func (l *listeners) tried(addr string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.bound == nil {
		l.bound = map[string]error{}
	}
	l.bound[addr] = err
}

// failed reports whether addr was tried and could not be bound.
func (l *listeners) failed(addr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bound[addr] != nil
}

// state is what became of addrs, for users who reach them at host and port.
func (l *listeners) state(host, port string, addrs []string) *dto.ComputeContainerDoorState {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := &dto.ComputeContainerDoorState{Host: host, Port: port, Failures: []dto.ComputeContainerListenFailure{}}
	for _, addr := range addrs {
		switch err, tried := l.bound[addr]; {
		case err != nil:
			out.Failures = append(out.Failures, dto.ComputeContainerListenFailure{Address: addr, Reason: listenReason(err), Message: err.Error()})
		case tried:
			out.Listening = true
		}
	}
	return out
}

func listenReason(err error) string {
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return dto.ListenInUse
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return dto.ListenDenied
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return dto.ListenNotLocal
	}
	return dto.ListenFailed
}
