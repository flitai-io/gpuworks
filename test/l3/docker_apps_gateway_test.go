//go:build docker

package l3

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// stubGateway stands in for the server's /v1 gateway behind the agent's
// gateway streams: it answers like the gateway does for a key it knows and
// records what reached it.
type stubGateway struct {
	srv *httptest.Server
	key string

	mu      sync.Mutex
	opened  []string // app IDs the agent opened gateway streams for
	seenKey []string // Authorization headers of the requests served
}

const stubGatewayBlob = 4 << 20

func newStubGateway(t *testing.T, key string) *stubGateway {
	t.Helper()
	g := &stubGateway{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.seenKey = append(g.seenKey, r.Header.Get("Authorization"))
		g.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+g.key {
			http.Error(w, `{"error":"invalid key"}`, http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"object":"list","data":[{"id":"stub-model"}]}`)
	})
	mux.HandleFunc("/v1/blob", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+g.key {
			http.Error(w, `{"error":"invalid key"}`, http.StatusUnauthorized)
			return
		}
		chunk := strings.Repeat("0123456789abcdef", 1024)
		for sent := 0; sent < stubGatewayBlob; sent += len(chunk) {
			_, _ = fmt.Fprint(w, chunk)
		}
	})
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

// open is the agent's opener of one gateway stream: a connection to the stub,
// as the data lane's stream reaches the server's gateway.
func (g *stubGateway) open(ctx context.Context, appID string) (net.Conn, error) {
	g.mu.Lock()
	g.opened = append(g.opened, appID)
	g.mu.Unlock()
	var d net.Dialer
	return d.DialContext(ctx, "tcp", g.srv.Listener.Addr().String())
}

func (g *stubGateway) openedFor() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.opened...)
}

func (g *stubGateway) requests() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.seenKey)
}

// An app in a real container reaches the node-local gateway endpoint with the
// URL and key it was given, and the connection arrives at the server's side
// as a gateway stream for its own instance: the answer, the status of a
// wrong key and a large body come back unchanged; with no server connection a
// connection is closed after the wait instead of hanging, and works again once
// the link is back.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppGatewayEndpointCarriesTheAppsConnections -v
func TestDockerAppGatewayEndpointCarriesTheAppsConnections(t *testing.T) {
	rig := newAppRig(t)
	id := newAppID(t)
	const key = "gpw-l3-app-key"
	hub := newStubGateway(t, key)
	spec := rig.spec(t, id)
	spec.GatewayPort = reservePort(t)
	spec.Env = map[string]string{
		"OPENAI_BASE_URL": fmt.Sprintf("http://127.0.0.1:%d/v1", spec.GatewayPort),
		"OPENAI_API_KEY":  key,
	}

	// The agent has no server connection yet.
	rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
	rig.waitStatus(id, 90*time.Second, "running", runningGen(1))
	env := appEnv(t, spec.WebPort)
	if env["OPENAI_BASE_URL"] != spec.Env["OPENAI_BASE_URL"] || env["OPENAI_API_KEY"] != key {
		t.Fatalf("the app's gateway settings = %q %q", env["OPENAI_BASE_URL"], env["OPENAI_API_KEY"])
	}

	t.Run("no_server_link_closes_the_connection_after_the_wait", func(t *testing.T) {
		began := time.Now()
		got := appCall(t, spec.WebPort, "/gateway/get?path="+q("/models"))
		if got.Error == "" || got.Status != 0 {
			t.Fatalf("a call with no server link = %+v, want a transport error", got)
		}
		if elapsed := time.Since(began); elapsed > 15*time.Second {
			t.Fatalf("the connection hung for %s", elapsed)
		}
		if hub.requests() != 0 || len(hub.openedFor()) != 0 {
			t.Fatalf("the stub saw %d requests and %v stream opens with no link", hub.requests(), hub.openedFor())
		}
	})

	rig.m.BindGateway(hub.open)

	t.Run("the_connection_arrives_as_a_stream_for_the_instance", func(t *testing.T) {
		got := appCall(t, spec.WebPort, "/gateway/get?path="+q("/models"))
		if got.Status != http.StatusOK || !strings.Contains(got.Body, "stub-model") {
			t.Fatalf("models through the gateway = %+v", got)
		}
		opened := hub.openedFor()
		if len(opened) == 0 {
			t.Fatal("no gateway stream was opened")
		}
		for _, appID := range opened {
			if appID != id {
				t.Fatalf("gateway streams opened for %v, want only %s", opened, id)
			}
		}
		hub.mu.Lock()
		seen := hub.seenKey[len(hub.seenKey)-1]
		hub.mu.Unlock()
		if seen != "Bearer "+key {
			t.Fatalf("the server saw the Authorization header %q", seen)
		}
	})

	t.Run("a_wrong_key_is_the_servers_answer", func(t *testing.T) {
		got := appCall(t, spec.WebPort, "/gateway/get?path="+q("/models")+"&key=gpw-wrong")
		if got.Status != http.StatusUnauthorized || !strings.Contains(got.Body, "invalid key") {
			t.Fatalf("models with a wrong key = %+v", got)
		}
	})

	t.Run("a_large_response_and_parallel_connections_come_through", func(t *testing.T) {
		got := appCall(t, spec.WebPort, "/gateway/get?path="+q("/blob"))
		if got.Status != http.StatusOK || len(got.Body) != stubGatewayBlob {
			t.Fatalf("blob through the gateway = status %d, %d bytes, want %d", got.Status, len(got.Body), stubGatewayBlob)
		}
		before := len(hub.openedFor())
		var wg sync.WaitGroup
		type reply struct {
			status int
			body   string
			err    error
		}
		replies := make(chan reply, 8)
		for i := 0; i < cap(replies); i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				status, body, err := appHTTP(t, spec.WebPort, "/gateway/get?path="+q("/models"))
				replies <- reply{status, body, err}
			}()
		}
		wg.Wait()
		close(replies)
		for r := range replies {
			if r.err != nil || r.status != http.StatusOK || !strings.Contains(r.body, `"status":200`) || !strings.Contains(r.body, "stub-model") {
				t.Fatalf("parallel call = %d %s %v", r.status, r.body, r.err)
			}
		}
		if opened := len(hub.openedFor()) - before; opened < 8 {
			t.Fatalf("8 parallel calls opened %d gateway streams, want one per connection", opened)
		}
	})

	t.Run("a_lost_link_closes_connections_and_a_new_link_serves_them", func(t *testing.T) {
		rig.m.BindGateway(nil)
		got := appCall(t, spec.WebPort, "/gateway/get?path="+q("/models"))
		if got.Error == "" {
			t.Fatalf("a call while the server link is down = %+v, want a transport error", got)
		}
		rig.m.BindGateway(hub.open)
		got = appCall(t, spec.WebPort, "/gateway/get?path="+q("/models"))
		if got.Status != http.StatusOK || !strings.Contains(got.Body, "stub-model") {
			t.Fatalf("models after the link came back = %+v", got)
		}
	})
}
