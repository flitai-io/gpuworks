package conn

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// queuedCancelContext models a parent whose Done already closed while its
// scheduled AfterFunc has not yet propagated cancellation to a child. Holding
// that callback makes the real cancellation/read-error race deterministic.
type queuedCancelContext struct {
	context.Context
	done       chan struct{}
	linked     chan struct{}
	linkedOnce sync.Once
	mu         sync.Mutex
	callbacks  []func()
}

func (c *queuedCancelContext) Done() <-chan struct{} { return c.done }
func (c *queuedCancelContext) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}
func (c *queuedCancelContext) AfterFunc(callback func()) func() bool {
	c.mu.Lock()
	i := len(c.callbacks)
	c.callbacks = append(c.callbacks, callback)
	c.mu.Unlock()
	c.linkedOnce.Do(func() { close(c.linked) })
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.callbacks[i] == nil {
			return false
		}
		c.callbacks[i] = nil
		return true
	}
}
func (c *queuedCancelContext) release() {
	c.mu.Lock()
	callbacks := slices.Clone(c.callbacks)
	clear(c.callbacks)
	c.mu.Unlock()
	for _, callback := range callbacks {
		if callback != nil {
			callback()
		}
	}
}

type shutdownReadError struct {
	gate <-chan struct{}
	err  error
}

func (r shutdownReadError) Read([]byte) (int, error) { <-r.gate; return 0, r.err }

func TestQueuedCancelContextReleasesEachChild(t *testing.T) {
	parent := &queuedCancelContext{Context: context.Background(), done: make(chan struct{}), linked: make(chan struct{})}
	first, cancelFirst := context.WithCancel(parent)
	defer cancelFirst()
	stop := parent.AfterFunc(func() { t.Error("stopped callback ran") })
	second, cancelSecond := context.WithCancel(parent)
	defer cancelSecond()
	if !stop() || stop() {
		t.Fatal("only the first stop should succeed")
	}
	close(parent.done)
	parent.release()
	if first.Err() != context.Canceled || second.Err() != context.Canceled {
		t.Fatal("queued cancellation did not reach both children")
	}
}

func TestServeParentCancellationWinsBeforeChildPropagation(t *testing.T) {
	parent := &queuedCancelContext{Context: context.Background(), done: make(chan struct{}), linked: make(chan struct{})}
	defer parent.release()
	gate := make(chan struct{})
	transportError := errors.New("transport closed during shutdown")
	c := &Conn{dec: json.NewDecoder(shutdownReadError{gate, transportError})}
	result := make(chan error, 1)
	go func() { result <- c.serve(parent) }()
	select {
	case <-parent.linked:
	case <-time.After(time.Second):
		t.Fatal("serve child cancellation was not linked")
	}
	close(parent.done) // Parent canceled, child callback deliberately queued.
	close(gate)        // The real transport may notice the shutdown first.
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("caller cancellation reported a lost connection: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("serve did not finish")
	}
}

func TestServeLiveParentPreservesTransportError(t *testing.T) {
	gate := make(chan struct{})
	close(gate)
	c := &Conn{dec: json.NewDecoder(shutdownReadError{gate, io.ErrUnexpectedEOF})}
	if err := c.serve(context.Background()); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("live connection error was hidden: %v", err)
	}
}

// Run closes the transport on the caller's Done. The session passed to
// serve may not have observed that cancellation yet.
func TestControlSessionTransportClose(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
	}{
		{"caller canceled", true},
		{"peer disconnected", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := &queuedCancelContext{Context: context.Background(), done: make(chan struct{}), linked: make(chan struct{})}
			defer caller.release()
			client, peer := net.Pipe()
			defer client.Close()
			defer peer.Close()
			server := &laneTestServer{sessionID: "sess-1"}
			go server.serveCtrl(peer, proto.LaneCtrl)
			c := New(Credentials{NodeUUID: "node-1"}, nil, nil, capabilityProber{}, slog.Default())
			result := make(chan error, 1)
			go func() {
				result <- c.runYamuxClient(caller, client, proto.LaneCtrl, false, false)
			}()
			select {
			case <-caller.linked: // Handshake complete, session cancellation still queued.
			case <-time.After(5 * time.Second):
				t.Fatal("control session was not established")
			}
			if tc.cancel {
				close(caller.done)
				_ = client.Close()
			} else {
				_ = peer.Close()
			}
			select {
			case err := <-result:
				if tc.cancel && err != nil {
					t.Fatalf("caller cancellation reported a lost connection: %v", err)
				}
				if !tc.cancel && err == nil {
					t.Fatal("peer disconnect was hidden")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("control session did not end")
			}
		})
	}
}
