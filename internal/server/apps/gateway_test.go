package apps

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// gatewayRig is a running gateway in front of a /v1 handler that records
// what reached it.
type gatewayRig struct {
	*rig
	gw      *Gateway
	mu      sync.Mutex
	reached []string // "path key"
}

func newGatewayRig(t *testing.T) *gatewayRig {
	t.Helper()
	g := &gatewayRig{rig: newRig(t)}
	v1 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.reached = append(g.reached, r.URL.Path+" "+r.Header.Get("Authorization"))
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	})
	g.gw = NewGateway(g.svc, func(presented string) (uint, bool) {
		identity, err := g.st.ResolveAPIKey(presented)
		return identity.KeyID, err == nil
	}, v1, g.svc.log)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.gw.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	eventually(t, func() bool { g.gw.runMu.Lock(); defer g.gw.runMu.Unlock(); return g.gw.ln != nil })
	return g
}

// request sends one request as if over a gateway stream of instance appID
// from node nodeUUID and returns the status and the error code.
func (g *gatewayRig) request(t *testing.T, nodeUUID, appID, key string) (int, string) {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	g.gw.ServeConn(nodeUUID, appID, server)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	go func() {
		auth := ""
		if key != "" {
			auth = "Authorization: Bearer " + key + "\r\n"
		}
		fmt.Fprintf(client, "GET /v1/models HTTP/1.1\r\nHost: gateway\r\n%sConnection: close\r\n\r\n", auth)
	}()
	resp, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body.Error.Code
}

// A request through a gateway stream reaches /v1 only with the gateway key
// of the instance the stream came from, from the node it is placed on.
func TestGatewayAdmitsOnlyTheInstancesOwnKey(t *testing.T) {
	g := newGatewayRig(t)
	g.connect(t, g.a, proto.CapApps)
	g.connect(t, g.b, proto.CapApps)
	g.installWeb(t)
	one := g.create(t, dto.AppInstanceCreateRequest{App: "web", NodeUUID: g.a.UUID})
	two := g.create(t, dto.AppInstanceCreateRequest{App: "web", NodeUUID: g.b.UUID})
	keyOne, _ := g.svc.RevealKey(t.Context(), one.ID)
	keyTwo, _ := g.svc.RevealKey(t.Context(), two.ID)

	if status, _ := g.request(t, g.a.UUID, one.ID, keyOne); status != http.StatusOK {
		t.Fatalf("own key: %d", status)
	}
	g.mu.Lock()
	reached := append([]string(nil), g.reached...)
	g.mu.Unlock()
	if len(reached) != 1 || reached[0] != "/v1/models Bearer "+keyOne {
		t.Fatalf("reached = %v", reached)
	}
	for _, tc := range []struct {
		name, node, app, key string
		status               int
		code                 string
	}{
		{"no key", g.a.UUID, one.ID, "", http.StatusUnauthorized, "UNAUTHORIZED"},
		{"wrong key", g.a.UUID, one.ID, "gw-not-a-key", http.StatusUnauthorized, "UNAUTHORIZED"},
		{"another instance's key", g.a.UUID, one.ID, keyTwo, http.StatusForbidden, "FORBIDDEN"},
		{"from another node", g.b.UUID, one.ID, keyOne, http.StatusForbidden, "FORBIDDEN"},
		{"unknown instance", g.a.UUID, "app-0000000000ff", keyOne, http.StatusForbidden, "FORBIDDEN"},
	} {
		if status, code := g.request(t, tc.node, tc.app, tc.key); status != tc.status || code != tc.code {
			t.Errorf("%s: %d %s, want %d %s", tc.name, status, code, tc.status, tc.code)
		}
	}
	// A reset key works at once; the old one no longer does.
	if err := g.svc.ResetKey(t.Context(), one.ID, 1); err != nil {
		t.Fatal(err)
	}
	newKey, _ := g.svc.RevealKey(t.Context(), one.ID)
	if status, _ := g.request(t, g.a.UUID, one.ID, newKey); status != http.StatusOK {
		t.Fatalf("reset key: %d", status)
	}
	if status, _ := g.request(t, g.a.UUID, one.ID, keyOne); status != http.StatusUnauthorized {
		t.Fatalf("old key after reset: %d", status)
	}
}

// /v1 asks the grant: an app that declares gateway and holds the grant
// reaches the models; with the grant withdrawn its own key is refused with
// APP_GRANT_MISSING; an app that does not declare gateway is refused as
// not asking for it.
func TestGatewayAsksTheGrant(t *testing.T) {
	g := newGatewayRig(t)
	g.connect(t, g.a, proto.CapApps)
	g.installWeb(t)
	inst := g.create(t, dto.AppInstanceCreateRequest{App: "web", NodeUUID: g.a.UUID})
	key, _ := g.svc.RevealKey(t.Context(), inst.ID)
	if status, _ := g.request(t, g.a.UUID, inst.ID, key); status != http.StatusOK {
		t.Fatalf("granted: %d", status)
	}
	app, _ := g.st.AppByName("web")
	app.Grants = nil
	if _, err := g.st.PutApp(app); err != nil {
		t.Fatal(err)
	}
	g.gw.forget(inst.ID)
	if status, code := g.request(t, g.a.UUID, inst.ID, key); status != http.StatusForbidden || code != "APP_GRANT_MISSING" {
		t.Fatalf("revoked: %d %s", status, code)
	}
	compose := strings.Replace(webOnly, "      gateway: true\n", "", 1)
	if compose == webOnly {
		t.Fatal("the fixture declares no gateway")
	}
	app.Compose, app.Grants = compose, grantsFor(t, compose, true)
	if _, err := g.st.PutApp(app); err != nil {
		t.Fatal(err)
	}
	g.gw.forget(inst.ID)
	if status, code := g.request(t, g.a.UUID, inst.ID, key); status != http.StatusForbidden || code != "FORBIDDEN" {
		t.Fatalf("undeclared: %d %s", status, code)
	}
}

// A stream that does not name an app instance is closed unread.
func TestGatewayClosesAStreamWithoutAnInstance(t *testing.T) {
	g := newGatewayRig(t)
	client, server := net.Pipe()
	defer client.Close()
	g.gw.ServeConn("node", "../etc", server)
	_ = client.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := client.Read(make([]byte, 1)); err == nil {
		t.Fatal("the stream was served")
	}
}

// The entry's lookups by name and by port answer from a cache that a change
// to any instance invalidates.
func TestEntryLookups(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.install(t, "notes", true)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: r.sharedStorage(t, "team", r.a, true)})
	got, ok := r.svc.EntryByName("notes")
	if !ok || got.ID != inst.ID || got.NodeUUID != r.a.UUID || got.WebPort != inst.WebPort || got.Mode != EntryPath || got.Running || got.Generation != 1 {
		t.Fatalf("by name = %+v %v", got, ok)
	}
	if _, ok := r.svc.EntryByName("nothing"); ok {
		t.Fatal("an unknown name resolved")
	}
	if _, ok := r.svc.EntryByPort(28801); ok {
		t.Fatal("an unassigned entry port resolved")
	}
	if err := r.svc.Restart(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.svc.EntryByName("notes"); got.Generation != 2 {
		t.Fatalf("after restart = %+v", got)
	}
	if err := r.svc.Delete(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.svc.EntryByName("notes"); ok {
		t.Fatal("a deleted instance resolved")
	}
}
