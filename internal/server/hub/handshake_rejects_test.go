package hub

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// All hellos come from loopback. The working credential differs from the
// refused one, as when the agent re-enrolls after a bad_token.
func TestFormalReconnectResolvesOnlyItsAgentRefusals(t *testing.T) {
	h := newTestHub(t)
	uuid, token := newTestNode(t, h.store)
	srv := httptest.NewServer(http.HandlerFunc(h.ServeWS))
	t.Cleanup(srv.Close)
	first := proto.Hello{ProtoMin: 1, ProtoMax: 1, NodeToken: "wrong-key", InstanceID: "process-a", HostSystemUUID: "1234-abcd", OwnModelsDir: "/one/models"}
	reject := func(hello proto.Hello) {
		t.Helper()
		var refused proto.Reject
		readEnvelopeInto(t, sendCtrlHello(t, srv, hello), proto.TReject, &refused)
		if refused.Reason != proto.RejectBadToken {
			t.Fatalf("unexpected refusal %q", refused.Reason)
		}
	}
	enroll := func(hello proto.Hello) {
		t.Helper()
		hello.NodeToken = token
		dec := sendCtrlHello(t, srv, hello)
		readEnvelopeInto(t, dec, proto.TRegistered, nil)
		readEnvelopeInto(t, dec, proto.THello, nil)
	}
	reject(first)
	other := first
	other.InstanceID = "process-b"
	other.OwnModelsDir = "/two/models"
	reject(other)
	smoke := first
	smoke.Smoke = true
	enroll(smoke)
	if h.RecentRejects()[1].Resolved {
		t.Fatal("smoke handshake cleared the refusal")
	}
	// A process reconnects even when it can no longer report machine facts.
	recovered := first
	recovered.HostSystemUUID = ""
	enroll(recovered)
	waitFor(t, 3*time.Second, func() bool { return h.RecentRejects()[1].Resolved }, "process reconnect resolved the refusal")
	events := h.RecentRejects()
	if len(events) != 2 || events[0].Resolved || !h.Online(uuid) {
		t.Fatalf("after reconnect: %+v", events)
	}
	// A later rejection is a new incident. A restart of the same installation
	// can resolve it even after switching process ID and credential.
	reject(first)
	if h.RecentRejects()[0].Resolved {
		t.Fatal("new refusal inherited a previous recovery")
	}
	restarted := first
	restarted.InstanceID = "after-restart"
	enroll(restarted)
	waitFor(t, 3*time.Second, func() bool { return h.RecentRejects()[0].Resolved }, "restarted installation recovered")
	if h.RecentRejects()[1].Resolved {
		t.Fatal("cleared a separate installation on the same host")
	}
}

func TestDataLaneRefusalResolvesOnMatchingAttach(t *testing.T) {
	h := newTestHub(t)
	_, token := newTestNode(t, h.store)
	srv := httptest.NewServer(http.HandlerFunc(h.ServeWS))
	t.Cleanup(srv.Close)
	_, reg := dialCtrlLane(t, srv, token)
	for _, id := range []string{"other-session", reg.SessionID} {
		if reply := dialDataRaw(t, srv, proto.DataHello{NodeToken: "wrong-key", SessionID: id}); reply.T != proto.TReject {
			t.Fatalf("data reply: %s", reply.T)
		}
	}
	if reply := dialDataRaw(t, srv, proto.DataHello{NodeToken: token, SessionID: reg.SessionID}); reply.T != proto.TDataAck {
		t.Fatalf("data reply: %s", reply.T)
	}
	waitFor(t, 3*time.Second, func() bool { return h.RecentRejects()[0].Resolved }, "data session recovered")
	if h.RecentRejects()[1].Resolved {
		t.Fatal("cleared another data session")
	}
}
