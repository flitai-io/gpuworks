package netnsdial

import (
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"

	"golang.org/x/sys/unix"
)

func dial(ctx context.Context, pid int, address string, verify Verify) (net.Conn, error) {
	target, err := os.Open("/proc/" + strconv.Itoa(pid) + "/ns/net")
	if err != nil {
		return nil, fmt.Errorf("%w: open its network namespace: %w", ErrTargetGone, err)
	}
	defer func() { _ = target.Close() }()
	if err := verify(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTargetGone, err)
	}

	type result struct {
		conn net.Conn
		err  error
	}
	done := make(chan result, 1)
	go func() {
		// The namespace belongs to the thread. Go starts new threads from a
		// template thread once a goroutine is locked, so none inherits it.
		runtime.LockOSThread()
		own, err := os.Open("/proc/thread-self/ns/net")
		if err != nil {
			runtime.UnlockOSThread()
			done <- result{err: fmt.Errorf("open the agent's network namespace: %w", err)}
			return
		}
		defer func() { _ = own.Close() }()
		if err := unix.Setns(int(target.Fd()), unix.CLONE_NEWNET); err != nil {
			runtime.UnlockOSThread()
			done <- result{err: fmt.Errorf("enter the container's network namespace: %w", err)}
			return
		}
		// One literal address: the dialer makes the socket on this goroutine,
		// so on this thread, and a socket keeps the namespace it was made in.
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", address)
		if unix.Setns(int(own.Fd()), unix.CLONE_NEWNET) == nil {
			runtime.UnlockOSThread()
		}
		// Otherwise the goroutine ends still locked, which ends the thread:
		// it must not run anything else in the container's namespace.
		done <- result{conn, err}
	}()
	r := <-done
	return r.conn, r.err
}
