package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-yamux/v5"

	"gpuworks.ai/gpuworks/internal/proto"
)

// computeContainersStub records what the hub asks of the service.
type computeContainersStub struct {
	mu       sync.Mutex
	asked    int
	err      error
	statuses chan proto.ComputeContainerStatus
}

func (w *computeContainersStub) NodeState(uint) ([]proto.ComputeContainer, *proto.ComputeContainerNetwork, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked++
	return []proto.ComputeContainer{{ID: "cc-0123456789ab"}}, &proto.ComputeContainerNetwork{}, w.err
}

func (w *computeContainersStub) HandleStatus(_ uint, st proto.ComputeContainerStatus) error {
	w.statuses <- st
	return nil
}

// computeContainerNode is a node connected over real WebSockets and yamux.
type computeContainerNode struct {
	h    *Hub
	uuid string
	w    *computeContainersStub
	ctrl io.ReadWriter
	dec  *json.Decoder
	lane *yamux.Session
}

func newComputeContainerNode(t *testing.T, stub *computeContainersStub, caps ...string) *computeContainerNode {
	t.Helper()
	stub.statuses = make(chan proto.ComputeContainerStatus, 16)
	n := &computeContainerNode{h: newTestHub(t), w: stub}
	n.h.SetComputeContainers(stub)
	var token string
	n.uuid, token = newTestNode(t, n.h.store)
	srv := httptest.NewServer(http.HandlerFunc(n.h.ServeWS))
	t.Cleanup(srv.Close)
	t.Cleanup(n.h.StopSessions)
	_, ctrl, dec, reg := openCtrlLane(t, srv.URL, token, caps)
	n.ctrl, n.dec = ctrl, dec
	n.lane = dialDataLane(t, srv, proto.DataHello{NodeToken: token, SessionID: reg.SessionID})
	// Until it is attached a stream goes over the control lane, where this
	// node does not listen.
	waitFor(t, sessionEndWait, func() bool { return n.h.DataLaneState(n.uuid) == "attached" }, "the data lane to attach")
	return n
}

func (n *computeContainerNode) report(t *testing.T, id string) {
	t.Helper()
	if err := json.NewEncoder(n.ctrl).Encode(proto.Envelope{T: proto.TStatusComputeContainer, D: mustJSON(t, proto.ComputeContainerStatus{ID: id})}); err != nil {
		t.Fatal(err)
	}
}

func TestAReplayCarriesTheComputeContainersOfACapableNode(t *testing.T) {
	stub := &computeContainersStub{}
	n := newComputeContainerNode(t, stub, proto.CapComputeContainers)
	var ds proto.DesiredState
	readEnvelopeInto(t, n.dec, proto.TStateSync, &ds)
	if len(ds.ComputeContainers) != 1 || ds.ComputeContainers[0].ID != "cc-0123456789ab" || ds.ComputeContainerNetwork == nil {
		t.Fatalf("replay carries %+v, %+v", ds.ComputeContainers, ds.ComputeContainerNetwork)
	}
}

func TestAReplayAsksNothingForANodeWithoutComputeContainers(t *testing.T) {
	stub := &computeContainersStub{}
	n := newComputeContainerNode(t, stub)
	var ds proto.DesiredState
	readEnvelopeInto(t, n.dec, proto.TStateSync, &ds)
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if stub.asked != 0 || ds.ComputeContainers != nil || ds.ComputeContainerNetwork != nil {
		t.Fatalf("asked %d times, replay carries %+v", stub.asked, ds.ComputeContainers)
	}
}

// A list that could not be read must not reach the node as an empty one.
func TestAReplayFailsWhenTheComputeContainersCannotBeRead(t *testing.T) {
	stub := &computeContainersStub{}
	n := newComputeContainerNode(t, stub, proto.CapComputeContainers)
	readEnvelopeInto(t, n.dec, proto.TStateSync, nil)
	broken := errors.New("disk I/O error")
	stub.mu.Lock()
	stub.err = broken
	stub.mu.Unlock()
	if _, _, err := n.h.session(n.uuid).buildReplay(); !errors.Is(err, broken) {
		t.Fatalf("err = %v", err)
	}
}

func TestComputeContainerReportsArriveInOrder(t *testing.T) {
	n := newComputeContainerNode(t, &computeContainersStub{}, proto.CapComputeContainers)
	readEnvelopeInto(t, n.dec, proto.TStateSync, nil)
	for _, id := range []string{"cc-000000000001", "cc-000000000002", "cc-000000000003"} {
		n.report(t, id)
	}
	for _, want := range []string{"cc-000000000001", "cc-000000000002", "cc-000000000003"} {
		select {
		case st := <-n.w.statuses:
			if st.ID != want {
				t.Fatalf("got %s, want %s", st.ID, want)
			}
		case <-time.After(sessionEndWait):
			t.Fatalf("no report of %s", want)
		}
	}
}

// serveOneTunnel answers the next stream of the lane with reply, reports its
// header, and echoes what follows an accepted one.
func (n *computeContainerNode) serveOneTunnel(reply string) <-chan proto.StreamHeader {
	got := make(chan proto.StreamHeader, 1)
	go func() {
		stream, err := n.lane.AcceptStream()
		if err != nil {
			return
		}
		defer stream.Close()
		r := bufio.NewReader(stream)
		line, _ := r.ReadBytes('\n')
		var hdr proto.StreamHeader
		_ = json.Unmarshal(line, &hdr)
		got <- hdr
		_, _ = io.WriteString(stream, reply)
		_, _ = io.Copy(stream, r)
	}()
	return got
}

func TestAComputeContainerTunnelCarriesEveryByteAfterTheReply(t *testing.T) {
	n := newComputeContainerNode(t, &computeContainersStub{}, proto.CapComputeContainers)
	// The container's first bytes come in the same write as the reply.
	hdr := n.serveOneTunnel("{}\nSSH-2.0-test\n")
	ctx, cancel := context.WithTimeout(context.Background(), sessionEndWait)
	defer cancel()
	conn, err := n.h.OpenComputeContainerTunnel(ctx, n.uuid, "cc-0123456789ab", 22)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if h := <-hdr; h.Kind != proto.StreamComputeContainerTunnel || h.Ref != "cc-0123456789ab" || h.Port != 22 {
		t.Fatalf("header %+v", h)
	}
	if _, err := io.WriteString(conn, "hello\n"); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(sessionEndWait))
	want := "SSH-2.0-test\nhello\n"
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != want {
		t.Fatalf("read %q, %v", buf, err)
	}
}

func TestAComputeContainerTunnelReportsWhyItFailed(t *testing.T) {
	n := newComputeContainerNode(t, &computeContainersStub{}, proto.CapComputeContainers)
	open := func(timeout time.Duration) error {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		conn, err := n.h.OpenComputeContainerTunnel(ctx, n.uuid, "cc-0123456789ab", 8888)
		if err == nil {
			_ = conn.Close()
		}
		return err
	}
	n.serveOneTunnel(`{"code":"` + proto.ErrorComputeContainerPortRefused + `","message":"connection refused"}` + "\n")
	var refused *ComputeContainerTunnelError
	if err := open(sessionEndWait); !errors.As(err, &refused) || refused.Reply.Code != proto.ErrorComputeContainerPortRefused {
		t.Errorf("refused: %v", err)
	}
	n.serveOneTunnel("not json\n")
	if err := open(sessionEndWait); err == nil || errors.As(err, &refused) {
		t.Errorf("garbage: %v", err)
	}
	// A node that never answers holds the caller no longer than its context.
	n.serveOneTunnel("")
	if err := open(200 * time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("silent: %v", err)
	}
}
