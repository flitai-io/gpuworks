// Package netnsdial connects to a TCP port inside a container's network
// namespace, on the container's own loopback. A service that listens only on
// 127.0.0.1 in the container is reached, a port needs no publishing on the
// node, and one can be opened while the container runs.
package netnsdial

import (
	"context"
	"errors"
	"net"
	"strconv"
)

// ErrUnsupported: this platform has no network namespaces to enter.
var ErrUnsupported = errors.New("entering a container's network namespace is not supported on this platform")

// ErrInvalidTarget: the process or the port is not one a container can have.
var ErrInvalidTarget = errors.New("invalid container network target")

// ErrTargetGone: the process has no namespace to open, or Verify refused it.
var ErrTargetGone = errors.New("the container is gone")

// Verify is asked once the namespace of pid is open and before anything
// enters it: an error refuses it. A pid can be reused; an open namespace
// cannot change, so a verify that still finds the pid to be the container's
// proves whose namespace is held.
type Verify func() error

// Dial connects to 127.0.0.1:port in the network namespace of process pid
// (the container's init process on the node). The connection stays in that
// namespace; the caller's own is untouched.
func Dial(ctx context.Context, pid, port int, verify Verify) (net.Conn, error) {
	if pid <= 1 || port < 1 || port > 65535 || verify == nil {
		return nil, ErrInvalidTarget
	}
	return dial(ctx, pid, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), verify)
}
