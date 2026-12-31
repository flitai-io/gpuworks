package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestWebTermNodePolicyAndLegacyAgentCompatibility(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node := &store.Node{UUID: "node-pol-1", Name: "gpu-pol", RuntimeDriver: "docker"}
	if err := st.DB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	signer, admin := roleTestToken(t, st, "admin")

	t.Run("legacy_agent_without_webterm_policy_allows_both", func(t *testing.T) {
		mgr := webterm.New(st.WebTermRepo())
		router := Router(Deps{
			Store:      st,
			AuthSigner: signer,
			NodeCaps:   func(string) []string { return []string{proto.CapWebterm, proto.CapWebtermContainer} },
			Terminal: TerminalHooks{
				Sessions: mgr,
				Open: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
					a, b := net.Pipe()
					_ = b.Close()
					return a, nil
				},
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+node.UUID+"/terminal/settings", nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("preflight = %d %s", rec.Code, rec.Body.String())
		}
		var pf map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &pf); err != nil {
			t.Fatal(err)
		}
		if pf["can_open"] != true || pf["host_allowed"] != true || pf["container_allowed"] != true {
			t.Fatalf("legacy agent preflight = %+v, want all true", pf)
		}
	})

	t.Run("new_agent_host_disabled_refuses_host_with_cli_guidance", func(t *testing.T) {
		mgr := webterm.New(st.WebTermRepo())
		router := Router(Deps{
			Store:      st,
			AuthSigner: signer,
			NodeCaps: func(string) []string {
				return []string{proto.CapWebterm, proto.CapWebtermPolicy, proto.CapWebtermContainerAllow, proto.CapWebtermContainer}
			},
			Terminal: TerminalHooks{
				Sessions: mgr,
				Open: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
					a, b := net.Pipe()
					_ = b.Close()
					return a, nil
				},
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+node.UUID+"/terminal?target=host", nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorWebTermDisabledOnNode) || !strings.Contains(rec.Body.String(), "gpuworks-agent web-terminal --enable-host 30m") {
			t.Fatalf("host open = %d %s", rec.Code, rec.Body.String())
		}

		req = httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+node.UUID+"/terminal/settings", nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var pf map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &pf); err != nil {
			t.Fatal(err)
		}
		if pf["host_allowed"] != false || pf["host_reason_code"] != messages.ErrorWebTermDisabledOnNode || pf["container_allowed"] != true {
			t.Fatalf("preflight = %+v", pf)
		}
	})

	t.Run("new_agent_container_disabled_refuses_container_with_cli_guidance", func(t *testing.T) {
		mgr := webterm.New(st.WebTermRepo())
		router := Router(Deps{
			Store:      st,
			AuthSigner: signer,
			NodeCaps:   func(string) []string { return []string{proto.CapWebterm, proto.CapWebtermPolicy, proto.CapWebtermHost} },
			Terminal: TerminalHooks{
				Sessions: mgr,
				Open: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
					a, b := net.Pipe()
					_ = b.Close()
					return a, nil
				},
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+node.UUID+"/terminal?target=container&ref=ctr-1", nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorWebTermDisabledOnNode) || !strings.Contains(rec.Body.String(), "gpuworks-agent web-terminal --enable-container 30m") {
			t.Fatalf("container open = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("agent_temp_window_expiry_exit_frame_surfaces_code", func(t *testing.T) {
		mgr := webterm.New(st.WebTermRepo())
		peerReady := make(chan net.Conn, 1)
		router := Router(Deps{
			Store:      st,
			AuthSigner: signer,
			NodeCaps:   func(string) []string { return []string{proto.CapWebterm, proto.CapWebtermPolicy, proto.CapWebtermHost} },
			Terminal: TerminalHooks{
				Sessions: mgr,
				Open: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
					a, b := net.Pipe()
					peerReady <- b
					return a, nil
				},
			},
		})
		srv := httptest.NewServer(router)
		defer srv.Close()

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/nodes/" + node.UUID + "/terminal?target=host"
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + admin}},
		})
		if err != nil {
			t.Fatalf("dial ws: %v", err)
		}
		defer ws.CloseNow()
		peer := <-peerReady
		defer peer.Close()

		_ = proto.WriteTermFrame(peer, proto.TermExit, proto.EncodeExit(-1, proto.TermExitNodeWindowExpired))
		typ, msg, err := ws.Read(ctx)
		if err != nil || typ != websocket.MessageText || !strings.Contains(string(msg), messages.ErrorTerminalNodeWindowExpired) {
			t.Fatalf("expected TERMINAL_NODE_WINDOW_EXPIRED exit frame, got typ=%v msg=%q err=%v", typ, string(msg), err)
		}
	})
}
