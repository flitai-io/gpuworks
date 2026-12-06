package hub

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	agentconn "gpuworks.ai/gpuworks/internal/agent/conn"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestPerNodeTokenHandshakePersistsAgentInfo(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "hub_agent_management_handshake"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	n, token, err := st.CreateNodePending("managed-node")
	if err != nil {
		t.Fatal(err)
	}
	h := New(st, slog.Default())
	ts := httptest.NewServer(hServe(h))
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		c := agentconn.New(agentconn.Credentials{ServerURL: ts.URL, NodeToken: token}, func(uuid, issued string) error {
			if uuid != n.UUID || issued != token {
				t.Errorf("registered identity = %q/%q, want %q/%q", uuid, issued, n.UUID, token)
			}
			return nil
		}, noopHandlers{}, emptyProber{}, slog.Default())
		done <- c.Run(ctx)
	}()

	// register puts the session in the table before it persists the node as
	// online, so h.Online alone can be read before the state lands. The
	// handshake facts are recorded before either, so a node the store reads
	// as online must already carry them.
	waitFor(t, 10*time.Second, func() bool {
		got, err := st.NodeByUUID(n.UUID)
		return err == nil && got.State == store.NodeStateOnline
	}, "per-node token to persist the node as online")
	if !h.Online(n.UUID) {
		t.Fatal("per-node token did not establish an online session")
	}
	got, err := st.NodeByUUID(n.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.NodeStateOnline || got.Name != "managed-node" || got.AgentVersion == "" || got.LastRemoteAddr == "" {
		t.Fatalf("node info after handshake = %+v", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("agent did not stop")
	}
}

func TestRejectedTokenReturnsExplicitRejectError(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "hub_agent_management_reject"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	h := New(st, slog.Default())
	ts := httptest.NewServer(hServe(h))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c := agentconn.New(agentconn.Credentials{ServerURL: ts.URL, NodeToken: "wrong-token"}, nil, noopHandlers{}, emptyProber{}, slog.Default())
	err = c.Run(ctx)
	var rejected *agentconn.RejectError
	if !errors.As(err, &rejected) || rejected.Reason != "bad_token" {
		t.Fatalf("Run error = %v, want bad_token RejectError", err)
	}
}

func TestRejectedTokenDoesNotTrustUnverifiedUUID(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "hub_agent_management_reject_uuid"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := st.CreateNodePending("known-node")
	if err != nil {
		t.Fatal(err)
	}
	h := New(st, slog.Default())
	ts := httptest.NewServer(hServe(h))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c := agentconn.New(agentconn.Credentials{ServerURL: ts.URL, NodeUUID: n.UUID, NodeToken: "wrong-token"}, nil, noopHandlers{}, emptyProber{}, slog.Default())
	var rejected *agentconn.RejectError
	if err := c.Run(ctx); !errors.As(err, &rejected) || rejected.Reason != "bad_token" {
		t.Fatalf("Run error = %v, want bad_token RejectError", err)
	}
	got, err := st.NodeByUUID(n.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastRejectReason != "" || got.LastRejectAt != nil {
		t.Fatalf("unverified UUID polluted reject info = %q/%v", got.LastRejectReason, got.LastRejectAt)
	}
	events := h.RecentRejects()
	if len(events) == 0 || events[0].Reason != "bad_token" || events[0].TokenPrefix != "wrong-to" {
		t.Fatalf("recent reject events = %+v", events)
	}
}

func TestSmokeHandshakeDoesNotRegisterSession(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "hub_agent_management_smoke"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := st.CreateNodePending("smoke-node")
	if err != nil {
		t.Fatal(err)
	}
	h := New(st, slog.Default())
	ts := httptest.NewServer(hServe(h))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c := agentconn.New(agentconn.Credentials{ServerURL: ts.URL, NodeToken: token, Smoke: true}, nil, nil, emptyProber{}, slog.Default())
	if err := c.Run(ctx); err != nil {
		t.Fatalf("smoke Run: %v", err)
	}
	if h.SessionCount() != 0 {
		t.Fatalf("smoke registered %d sessions", h.SessionCount())
	}
}

func hServe(h *Hub) http.HandlerFunc { return h.ServeWS }

// A recovered refusal stays in diagnostics. Entries are newest first.
func checkRejects(t *testing.T, h *Hub, want ...bool) {
	t.Helper()
	waitFor(t, 3*time.Second, func() bool {
		var got []bool
		for _, e := range h.RecentRejects() {
			got = append(got, e.Resolved)
		}
		return slices.Equal(got, want)
	}, "refusal history")
}

func TestDataCredentialNoticeFollowsTheAuthenticatedNode(t *testing.T) {
	h := newTestHub(t)
	srv := httptest.NewServer(hServe(h))
	t.Cleanup(srv.Close)
	a, tokenA := newTestNode(t, h.store)
	_, tokenB := newTestNode(t, h.store)
	connect := func(token string) string {
		_, reg := dialCtrlLane(t, srv, token)
		return reg.SessionID
	}
	data := func(token, session, want string) {
		t.Helper()
		if got := dialDataRaw(t, srv, proto.DataHello{NodeToken: token, SessionID: session}); got.T != want {
			t.Fatalf("data handshake = %q, want %q", got.T, want)
		}
	}
	sa, sb := connect(tokenA), connect(tokenB)
	data("wrong-A", sa, proto.TReject)
	data(tokenA, sa, proto.TDataAck)
	checkRejects(t, h, true)

	_, rotated, err := h.store.RegenerateNodeToken(a)
	if err != nil {
		t.Fatal(err)
	}
	h.Kick(a)
	waitFor(t, 3*time.Second, func() bool { return !h.Online(a) }, "old control session removed")
	data(tokenA, sa, proto.TReject) // An old request arrived after rotation.
	data("wrong-B", sb, proto.TReject)
	data(tokenB, sb, proto.TDataAck)
	checkRejects(t, h, true, false, true) // B recovered, A still has a refused data connection.
	sa = connect(rotated)
	checkRejects(t, h, true, false, true)
	data(rotated, sa, proto.TDataAck)
	checkRejects(t, h, true, true, true)
}

func TestControlRefusalRecoveryAfterRestart(t *testing.T) {
	const installA = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name, a, b string
		recovers   bool
	}{
		{"distinct installations", installA, "0000000000000000000000000000000b", true},
		{"copied installation marker after Hub restart", installA, installA, false},
		{"legacy agents with no marker", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHub(t)
			srv := httptest.NewServer(hServe(h))
			t.Cleanup(srv.Close)
			a, tokenA := newTestNode(t, h.store)
			b, tokenB := newTestNode(t, h.store)
			// Root installations can share every host and model-directory hint.
			hello := proto.Hello{ProtoMin: 1, ProtoMax: 1, Hostname: "same-host",
				HostSystemUUID: "ddcc2034-83ab-4234-950a-170344433120"}
			connect := func(node, token, install, process string) {
				t.Helper()
				hello.NodeToken, hello.InstallationID, hello.InstanceID = token, install, process
				dialCtrlLaneWithHello(t, srv, hello)
				waitFor(t, 3*time.Second, func() bool {
					s := h.session(node)
					return s != nil && s.upgradeHandshakeComplete.Load()
				}, "completed control handshake")
			}
			connect(a, tokenA, tc.a, "A-original")
			h.Kick(a)
			waitFor(t, 3*time.Second, func() bool { return !h.Online(a) }, "A offline")
			if tc.a != "" && tc.a == tc.b {
				connect(b, tokenB, tc.b, "B-original")
				h.Kick(b)
				waitFor(t, 3*time.Second, func() bool { return !h.Online(b) }, "B offline")
				h = New(h.store, slog.Default())
				srv = httptest.NewServer(hServe(h))
				t.Cleanup(srv.Close)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			c := agentconn.New(agentconn.Credentials{ServerURL: srv.URL, NodeToken: "incorrect-token", InstallationID: tc.a, Smoke: true,
				HostSystemUUID: func() string { return hello.HostSystemUUID }}, nil, noopHandlers{}, emptyProber{}, slog.Default())
			var refused *agentconn.RejectError
			if err := c.Run(ctx); !errors.As(err, &refused) || refused.Reason != proto.RejectBadToken {
				t.Fatalf("rejected hello: %v", err)
			}
			checkRejects(t, h, false)

			probe := agentconn.New(agentconn.Credentials{ServerURL: srv.URL, NodeToken: tokenA, InstallationID: tc.a, Smoke: true}, nil, nil, nil, slog.Default())
			if err := probe.Run(ctx); err != nil {
				t.Fatal(err)
			}
			checkRejects(t, h, false)
			connect(b, tokenB, tc.b, "B-restarted")
			checkRejects(t, h, false)
			connect(a, tokenA, tc.a, "A-restarted")
			checkRejects(t, h, tc.recovers)
			h.Kick(a)
			waitFor(t, 3*time.Second, func() bool { return !h.Online(a) }, "recovered agent offline")
			checkRejects(t, h, tc.recovers)
		})
	}
}
