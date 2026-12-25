package hub

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-yamux/v5"

	agentconn "gpuworks.ai/gpuworks/internal/agent/conn"
	"gpuworks.ai/gpuworks/internal/agentconf"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Both addresses reach the same agent, so the new data connection must
// authenticate against the original ctrl session. Keep the old address live
// and count every connection to it, including any stray reconnects.
type serverDialAddresses struct {
	net.Listener
	incoming chan net.Conn
	ctx      context.Context
}

func (l *serverDialAddresses) Accept() (net.Conn, error) {
	select {
	case c := <-l.incoming:
		return c, nil
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	}
}

// movedNode is an online server_dial node with its data lane attached, whose
// one agent answers at every address given to serve.
type movedNode struct {
	h     *Hub
	node  *store.Node
	s     *Session
	old   net.Listener
	dials *atomic.Int32 // accepted at old: ctrl, then data
	serve func(net.Listener) *atomic.Int32
}

func newMovedNode(t *testing.T) *movedNode {
	t.Helper()
	h, node, token := newServerDialReconnectNode(t)
	old := listenForReconnect(t, h, node)
	ctx, cancel := context.WithCancel(t.Context())
	ln := &serverDialAddresses{Listener: old, incoming: make(chan net.Conn), ctx: ctx}
	var workers sync.WaitGroup
	serve := func(front net.Listener) *atomic.Int32 {
		var count atomic.Int32
		workers.Go(func() {
			for {
				c, err := front.Accept()
				if err != nil {
					return
				}
				count.Add(1)
				select {
				case ln.incoming <- c:
				case <-ctx.Done():
					_ = c.Close()
					return
				}
			}
		})
		// Registered after the cleanup that waits for the workers, so it runs
		// first and ends their Accept.
		t.Cleanup(func() { _ = front.Close() })
		return &count
	}
	t.Cleanup(func() {
		cancel()
		workers.Wait()
	})
	creds := agentconn.Credentials{NodeUUID: node.UUID, NodeToken: token, ConnectMode: agentconf.ServerDial, DataLane: true}
	workers.Go(func() {
		err := agentconn.ServeServerDial(ctx, ln, func() *agentconn.Conn {
			return agentconn.New(creds, nil, reverseDataHandlers{}, emptyProber{}, h.log)
		}, nil)
		if err != nil {
			t.Errorf("serve server_dial: %v", err)
		}
	})
	m := &movedNode{h: h, node: node, old: old, dials: serve(old), serve: serve}
	if err := h.ReconnectServerDial(ctx, node.UUID); err != nil {
		t.Fatal(err)
	}
	if m.s = h.session(node.UUID); m.s == nil {
		t.Fatal("control session missing")
	}
	m.waitAttached(t, m.dials, 2, 3*time.Second)
	return m
}

// moveTo stores addr and does what the address endpoint does after it.
func (m *movedNode) moveTo(t *testing.T, addr string) {
	t.Helper()
	if err := m.h.store.SetNodeServerDialAddress(m.node.UUID, addr); err != nil {
		t.Fatal(err)
	}
	m.h.ResetServerDialBackoff(m.node.UUID)
}

func (m *movedNode) lane() *yamux.Session {
	m.s.dataMu.Lock()
	defer m.s.dataMu.Unlock()
	return m.s.data
}

func (m *movedNode) dropLane(t *testing.T) {
	t.Helper()
	lane := m.lane()
	if lane == nil {
		t.Fatal("no data lane to drop")
	}
	_ = lane.Close()
}

func (m *movedNode) waitAttached(t *testing.T, dials *atomic.Int32, want int32, within time.Duration) {
	t.Helper()
	waitFor(t, within, func() bool {
		return dials.Load() == want && m.s.DataLaneState() == "attached"
	}, "the data lane")
}

func TestServerDialAddressChangeRestartsDataLaneAtNewAddress(t *testing.T) {
	m := newMovedNode(t)
	first := m.lane()

	// The intermediate endpoint accepts TCP but never sends a challenge.
	stalled := listenForReconnect(t, m.h, m.node)
	m.h.ResetServerDialBackoff(m.node.UUID)
	assertReverseModelData(t, m.s)
	if first.IsClosed() || m.lane() != first {
		t.Fatal("the address change ended an attached data lane")
	}
	m.dropLane(t)
	raw := acceptStalledDial(t, stalled)

	// The next update must interrupt authentication, not wait for its 15s deadline.
	current := listenForReconnect(t, m.h, m.node)
	count := m.serve(current)
	m.h.ResetServerDialBackoff(m.node.UUID)
	assertStalledDialClosed(t, raw)
	m.waitAttached(t, count, 1, 3*time.Second)
	assertReverseModelData(t, m.s)

	// Lose the replacement once more to exercise the normal retry path.
	m.dropLane(t)
	m.waitAttached(t, count, 2, 3*time.Second)
	assertReverseModelData(t, m.s)
	if m.h.session(m.node.UUID) != m.s || m.dials.Load() != 2 {
		t.Fatalf("ctrl replaced or old endpoint redialed: original ctrl=%v old accepts=%d", m.h.session(m.node.UUID) == m.s, m.dials.Load())
	}
}

// A mistyped address must not take the data lane from a node that works.
func TestServerDialAddressChangeKeepsAttachedDataLane(t *testing.T) {
	m := newMovedNode(t)
	first := m.lane()
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = dead.Close()
	m.moveTo(t, dead.Addr().String())
	select {
	case <-first.CloseChan():
		t.Fatal("the address change closed an attached data lane")
	case <-time.After(500 * time.Millisecond):
	}
	assertReverseModelData(t, m.s)

	// Correcting it leaves the lane alone too; the address serves once it drops.
	next := listenForReconnect(t, m.h, m.node)
	count := m.serve(next)
	m.h.ResetServerDialBackoff(m.node.UUID)
	assertReverseModelData(t, m.s)
	if m.lane() != first || count.Load() != 0 {
		t.Fatalf("lane replaced=%v, dials to the new address=%d", m.lane() != first, count.Load())
	}
	m.dropLane(t)
	m.waitAttached(t, count, 1, 3*time.Second)
	if m.dials.Load() != 2 {
		t.Fatalf("old address dialed again: accepts=%d", m.dials.Load())
	}
}

func TestServerDialAddressChangeInterruptsRetryWait(t *testing.T) {
	m := newMovedNode(t)
	// This address hangs up on every dial, so each attempt fails at once.
	refusing := listenForReconnect(t, m.h, m.node)
	m.dropLane(t)
	for range 5 {
		_ = acceptStalledDial(t, refusing).Close()
	}
	// The wait after the fifth failure is 3.2s.
	next, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	count := m.serve(next)
	m.moveTo(t, next.Addr().String())
	m.waitAttached(t, count, 1, 2*time.Second)
	assertReverseModelData(t, m.s)
}

// Without a stored address to read, the lane is dialed where it was last, not
// at the address the control connection was opened with.
func TestServerDialDataLaneFallsBackToLastAddress(t *testing.T) {
	moved := func(t *testing.T) (*movedNode, *atomic.Int32) {
		m := newMovedNode(t)
		next := listenForReconnect(t, m.h, m.node)
		count := m.serve(next)
		m.dropLane(t)
		m.waitAttached(t, count, 1, 3*time.Second)
		return m, count
	}
	t.Run("address emptied", func(t *testing.T) {
		m, count := moved(t)
		m.moveTo(t, "")
		m.dropLane(t)
		m.waitAttached(t, count, 2, 3*time.Second)
		if m.dials.Load() != 2 {
			t.Fatalf("first address dialed again: accepts=%d", m.dials.Load())
		}
	})
	t.Run("store unreadable", func(t *testing.T) {
		m, count := moved(t)
		lane := m.lane()
		if err := m.h.store.Close(); err != nil {
			t.Fatal(err)
		}
		m.h.ResetServerDialBackoff(m.node.UUID)
		assertReverseModelData(t, m.s)
		if lane.IsClosed() {
			t.Fatal("an unreadable store ended an attached data lane")
		}
		// The lane's own authentication reads the store too, so it does not
		// attach again here; what counts is where the server dials.
		m.dropLane(t)
		waitFor(t, 5*time.Second, func() bool { return count.Load() >= 3 }, "redials to the last address")
		if m.dials.Load() != 2 {
			t.Fatalf("first address dialed again: accepts=%d", m.dials.Load())
		}
	})
}

func TestServerDialSessionEndCancelsStalledDataDial(t *testing.T) {
	m := newMovedNode(t)
	stalled := listenForReconnect(t, m.h, m.node)
	m.dropLane(t)
	raw := acceptStalledDial(t, stalled)
	m.s.End(endRevoked)
	assertStalledDialClosed(t, raw)
	m.h.waitSessionWork()
	m.h.ResetServerDialBackoff(m.node.UUID)
	if err := stalled.(*net.TCPListener).SetDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if c, err := stalled.Accept(); err == nil {
		_ = c.Close()
		t.Fatal("the ended session dialed its data lane again")
	}
}

// The old address can finish its handshake just as the address changes: what
// it negotiated is not attached. Once a lane attached, a change is too late.
func TestServerDialCanceledAttemptAttachesNoDataLane(t *testing.T) {
	h := newTestHub(t)
	ctrl, _ := yamuxPairData(t)
	pc, _ := net.Pipe()
	t.Cleanup(func() { _ = pc.Close() })
	s := newSession(h, ctrl, pc)

	attempt := func() (context.Context, *yamux.Session) {
		ctx, cancel, live := s.beginDataDial()
		if !live {
			t.Fatal("live session refused a data dial")
		}
		t.Cleanup(cancel)
		lane, _ := yamuxPairData(t)
		return ctx, lane
	}
	ctx, stale := attempt()
	s.redialData()
	if s.attachDataVia(stale, laneVia{dialCtx: ctx}) || s.DataLaneState() != "none" {
		t.Fatalf("a canceled attempt attached its lane: state=%s", s.DataLaneState())
	}
	ctx, lane := attempt()
	if !s.attachDataVia(lane, laneVia{dialCtx: ctx}) {
		t.Fatal("a live attempt did not attach its lane")
	}
	s.redialData()
	if ctx.Err() != nil || lane.IsClosed() || s.DataLaneState() != "attached" {
		t.Fatalf("redial touched an attached lane: ctx=%v closed=%v state=%s", ctx.Err(), lane.IsClosed(), s.DataLaneState())
	}
	s.End(endRevoked)
	if _, _, live := s.beginDataDial(); live {
		t.Fatal("an ended session began a data dial")
	}
}
