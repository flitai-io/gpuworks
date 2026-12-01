package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/libp2p/go-yamux/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// appsHub is a hub with one registered session whose agent advertises caps,
// and an app instance of that node in the store.
func appsHub(t *testing.T, caps ...string) (*Hub, *Session, *yamux.Session, approw.Instance) {
	t.Helper()
	h := newTestHub(t)
	node, err := h.store.RegisterNode("apps-node", store.HashToken("apps-token"), "apps-node")
	if err != nil {
		t.Fatal(err)
	}
	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() { _ = serverConn.Close(); _ = clientConn.Close() })
	ys, agent := yamuxPairData(t)
	sess := newSession(h, ys, serverConn)
	sess.NodeUUID, sess.nodeID, sess.caps = node.UUID, node.ID, caps
	h.register(sess)
	t.Cleanup(func() { h.deregister(sess) })
	box, err := auth.NewSecretbox("hub-apps-test-master-secret-0123")
	if err != nil {
		t.Fatal(err)
	}
	h.store.SetSecretbox(box)
	if _, err := h.store.PutApp(approw.App{Name: "web", Source: approw.SourceImported, Compose: "x"}); err != nil {
		t.Fatal(err)
	}
	inst, err := h.store.CreateAppInstance(approw.NewInstance{ID: "app-0123456789ab", Name: "web", App: "web", NodeID: node.ID})
	if err != nil {
		t.Fatal(err)
	}
	return h, sess, agent, inst
}

func statusEnvelope(t *testing.T, st proto.AppStatus) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A report is persisted off the read loop, keeps the pull progress in
// memory while pulling, and a malformed one is dropped.
func TestStatusAppIsPersistedWithItsCode(t *testing.T) {
	h, sess, _, _ := appsHub(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.RunNodeQueues(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	sess.handle(proto.Envelope{T: proto.TStatusApp, D: statusEnvelope(t, proto.AppStatus{ID: "app-0123456789ab", State: proto.AppPulling, Generation: 1, Progress: 0.4})})
	if p, ok := h.AppProgress("app-0123456789ab"); !ok || p != 0.4 {
		t.Fatalf("progress = %v %v", p, ok)
	}
	waitApp(t, h, func(i approw.Instance) bool { return i.State == proto.AppPulling })
	sess.handle(proto.Envelope{T: proto.TStatusApp, D: statusEnvelope(t, proto.AppStatus{ID: "app-0123456789ab", State: proto.AppFailed, Generation: 1,
		Code: proto.ErrorAppPortInUse, Message: "port 28200 is in use"})})
	waitApp(t, h, func(i approw.Instance) bool { return i.State == proto.AppFailed && i.Code == proto.ErrorAppPortInUse })
	if _, ok := h.AppProgress("app-0123456789ab"); ok {
		t.Fatal("progress kept after the pull")
	}
	sess.handle(proto.Envelope{T: proto.TStatusApp, D: json.RawMessage(`{"id":"../etc","state":"running"}`)})
	h.ForgetAppProgress("app-0123456789ab")
}

func waitApp(t *testing.T, h *Hub, cond func(approw.Instance) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		inst, err := h.store.AppInstanceByID("app-0123456789ab")
		if err == nil && cond(inst) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("instance = %+v, %v", inst, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A node's full desired state carries its apps only for an agent that runs
// them, without the sandbox for one that cannot give it; a failure to render
// them fails the replay rather than send a state without them.
func TestFillAppsFitsTheAgent(t *testing.T) {
	spec := proto.AppDesiredState{ID: "app-0123456789ab", App: "web", Running: true, Sandbox: true, SandboxLimits: &proto.SandboxLimits{MaxContainers: 8}}
	for _, tc := range []struct {
		name    string
		caps    []string
		apps    int
		sandbox bool
	}{
		{"no apps", nil, 0, false},
		{"apps", []string{proto.CapApps}, 1, false},
		{"apps and sandbox", []string{proto.CapApps, proto.CapAppsSandbox}, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, sess, _, _ := appsHub(t, tc.caps...)
			var asked uint
			h.SetApps(func(nodeID uint) ([]proto.AppDesiredState, error) {
				asked = nodeID
				return []proto.AppDesiredState{spec}, nil
			}, nil)
			var ds proto.DesiredState
			if err := sess.fillApps(sess.nodeID, &ds); err != nil {
				t.Fatal(err)
			}
			if len(ds.Apps) != tc.apps || (tc.apps > 0 && (ds.Apps[0].Sandbox != tc.sandbox || (ds.Apps[0].SandboxLimits != nil) != tc.sandbox)) {
				t.Fatalf("apps = %+v", ds.Apps)
			}
			if tc.apps > 0 && asked != sess.nodeID {
				t.Fatalf("rendered node %d, want %d", asked, sess.nodeID)
			}
		})
	}
	h, sess, _, _ := appsHub(t, proto.CapApps)
	h.SetApps(func(uint) ([]proto.AppDesiredState, error) { return nil, errors.New("store down") }, nil)
	if err := sess.fillApps(sess.nodeID, &proto.DesiredState{}); err == nil {
		t.Fatal("a failed render did not fail the replay")
	}
}

// writeGatewayHeader opens a stream on the agent's side and writes its
// header.
func writeGatewayHeader(t *testing.T, agent *yamux.Session, hdr proto.StreamHeader) *yamux.Stream {
	t.Helper()
	stream, err := agent.OpenStream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(hdr)
	if _, err := stream.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
	return stream
}

// A gateway stream on the data lane, or on a single-lane session, reaches
// the gateway handler with its node and instance; a stream that names no
// instance, or of another kind, is reset; without a handler every one is.
func TestGatewayStreamsReachTheHandler(t *testing.T) {
	for _, lane := range []string{"data", "single"} {
		t.Run(lane, func(t *testing.T) {
			h, sess, _, _ := appsHub(t, proto.CapApps)
			got := make(chan [2]string, 4)
			h.SetApps(nil, func(nodeUUID, appID string, c net.Conn) {
				got <- [2]string{nodeUUID, appID}
				_, _ = io.WriteString(c, "hello")
				_ = c.Close()
			})
			server, agent := yamuxPairData(t)
			if lane == "data" {
				sess.attachData(server)
			} else {
				go sess.acceptSessionStreams(server)
			}
			stream := writeGatewayHeader(t, agent, proto.StreamHeader{Kind: proto.StreamGateway, Ref: "app-0123456789ab"})
			select {
			case g := <-got:
				if g != [2]string{sess.NodeUUID, "app-0123456789ab"} {
					t.Fatalf("handler got %v", g)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the handler never got the stream")
			}
			if b, err := io.ReadAll(stream); err != nil || string(b) != "hello" {
				t.Fatalf("read %q %v", b, err)
			}
			for _, hdr := range []proto.StreamHeader{{Kind: proto.StreamGateway, Ref: "not-an-app"}, {Kind: proto.StreamTunnel, Dst: "127.0.0.1:22"}} {
				refused := writeGatewayHeader(t, agent, hdr)
				_ = refused.SetReadDeadline(time.Now().Add(5 * time.Second))
				if _, err := io.ReadAll(refused); err == nil {
					t.Fatalf("%+v was not reset", hdr)
				}
			}
			select {
			case g := <-got:
				t.Fatalf("a refused stream reached the handler: %v", g)
			default:
			}
		})
	}
}

// Past the node's limit a gateway stream is reset; closing one gives its
// slot back.
func TestGatewayStreamsPerNodeAreBounded(t *testing.T) {
	old := gatewayStreamsPerNode
	gatewayStreamsPerNode = 1
	t.Cleanup(func() { gatewayStreamsPerNode = old })
	h, sess, _, _ := appsHub(t, proto.CapApps)
	held := make(chan net.Conn, 2)
	h.SetApps(nil, func(_, _ string, c net.Conn) { held <- c })
	server, agent := yamuxPairData(t)
	sess.attachData(server)
	writeGatewayHeader(t, agent, proto.StreamHeader{Kind: proto.StreamGateway, Ref: "app-0123456789ab"})
	first := <-held
	second := writeGatewayHeader(t, agent, proto.StreamHeader{Kind: proto.StreamGateway, Ref: "app-0123456789ab"})
	_ = second.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(second); err == nil {
		t.Fatal("a stream past the limit was served")
	}
	_ = first.Close()
	writeGatewayHeader(t, agent, proto.StreamHeader{Kind: proto.StreamGateway, Ref: "app-0123456789ab"})
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("the freed slot was not given back")
	}
}
