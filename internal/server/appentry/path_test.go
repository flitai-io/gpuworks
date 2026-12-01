package appentry

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/tunnelerr"
)

const pathName = "notes"

func pathInstance(running bool) apps.EntryTarget {
	return apps.EntryTarget{ID: "app-00000000beef", Name: pathName, NodeUUID: testNode, WebPort: testWebPort,
		Generation: 1, Mode: apps.EntryPath, Running: running}
}

// pathHarness is the path entry as the console's router mounts it: behind
// the console's security headers, for a user the router has authenticated.
type pathHarness struct {
	*harness
	console *httptest.Server
}

func newPathHarness(t *testing.T, upstream http.Handler) *pathHarness {
	t.Helper()
	h := newHarness(t, upstream)
	h.instances.setName(pathInstance(true))
	h.instances.setName(portInstance(1, true))
	console := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'self'; object-src 'none'")
		h.svc.ServePath(w, r, testAdmin)
	}))
	t.Cleanup(console.Close)
	return &pathHarness{harness: h, console: console}
}

func (h *pathHarness) get(path string, header http.Header, cookies ...*http.Cookie) *http.Response {
	h.t.Helper()
	return getWith(h.t, h.console.URL+path, header, cookies...)
}

func TestInstanceName(t *testing.T) {
	for path, want := range map[string]struct {
		name     string
		bare, ok bool
	}{
		"/app/notes":      {"notes", true, true},
		"/app/notes/":     {"notes", false, true},
		"/app/notes/a/b":  {"notes", false, true},
		"/app/":           {"", false, false},
		"/app/Notes/":     {"", false, false},
		"/app/../x/":      {"", false, false},
		"/apps/notes/":    {"", false, false},
		"/api/v1/app/x":   {"", false, false},
		"/app/notes%2Fx/": {"", false, false},
	} {
		name, bare, ok := InstanceName(path)
		if name != want.name || bare != want.bare || ok != want.ok {
			t.Errorf("%s = %q %v %v, want %+v", path, name, bare, ok, want)
		}
	}
}

// The request reaches the app with its path, query and own cookies, and
// with none of the console's credentials: not its session cookie, not an
// Authorization header, not an identity header the browser made up.
func TestPathEntryForwardsBelowThePrefixWithoutPlatformCredentials(t *testing.T) {
	seen := make(chan *http.Request, 1)
	h := newPathHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(r.Context())
		_, _ = io.WriteString(w, "page")
	}))
	header := http.Header{
		"Authorization":       {"Bearer console-jwt"},
		"Proxy-Authorization": {"Basic eDp5"},
		IdentityHeader:        {"forged.identity"},
	}
	resp := h.get("/app/notes/docs/a%20b?q=1", header,
		&http.Cookie{Name: "gpuworks_session", Value: "console-secret"},
		&http.Cookie{Name: "gpuworks_app_app-0123456789ab", Value: "entry"},
		&http.Cookie{Name: "theme", Value: "dark"})
	if got := body(t, resp); resp.StatusCode != http.StatusOK || got != "page" {
		t.Fatalf("status %d body %q", resp.StatusCode, got)
	}
	up := <-seen
	if up.URL.EscapedPath() != "/app/notes/docs/a%20b" || up.URL.RawQuery != "q=1" {
		t.Fatalf("upstream path %q query %q", up.URL.EscapedPath(), up.URL.RawQuery)
	}
	if got := up.Header.Values("Cookie"); !slices.Equal(got, []string{"theme=dark"}) {
		t.Fatalf("upstream cookies %q", got)
	}
	if up.Header.Get("Authorization") != "" || up.Header.Get("Proxy-Authorization") != "" {
		t.Fatalf("credentials forwarded: %v", up.Header)
	}
	if got := up.Header.Values(IdentityHeader); len(got) != 1 {
		t.Fatalf("identity headers %q", got)
	}
	id, err := VerifyIdentity(up.Header.Get(IdentityHeader), NewIdentityKeys(testMaster).Secret(pathInstance(true).ID), h.clock.now())
	if err != nil || id.UserID != testAdmin.ID || id.Username != testAdmin.Username || id.Role != "admin" || id.Instance != pathName ||
		id.Expires-id.IssuedAt != int64(IdentityTTL/time.Second) {
		t.Fatalf("identity %+v, %v", id, err)
	}
	if calls := h.tunnel.calls(); len(calls) != 1 || calls[0] != fmt.Sprintf("%s→127.0.0.1:%d", testNode, testWebPort) {
		t.Fatalf("tunnel calls %v", calls)
	}
	// The console may frame the app; nobody else.
	if resp.Header.Get("X-Frame-Options") != "" || resp.Header.Get("Content-Security-Policy") != pathFramePolicy {
		t.Fatalf("framing headers %v", resp.Header)
	}
}

// An app below the console's origin sets cookies only for its own prefix,
// never under a platform cookie's name or for another domain, and cannot
// widen a service worker's scope or clear the origin's data.
func TestPathEntryKeepsTheAppsCookiesWithinItsPrefix(t *testing.T) {
	h := newPathHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, c := range []string{
			"a=1",
			"b=2; Path=/app/notes/sub; HttpOnly",
			"f=6; Path=/app/notes",
			"c=3; Path=/",
			"d=4; Path=/app/notesx",
			"e=5; Domain=example.com; Path=/app/notes/",
			"gpuworks_session=stolen; Path=/app/notes/",
			"GPUWORKS_APP_x=1",
			"not a cookie",
		} {
			w.Header().Add("Set-Cookie", c)
		}
		w.Header().Set("Service-Worker-Allowed", "/")
		w.Header().Set("Clear-Site-Data", `"cookies"`)
		w.Header().Set("Location", "/app/notes/next")
		w.WriteHeader(http.StatusSeeOther)
	}))
	resp := h.get("/app/notes/login", nil)
	resp.Body.Close()
	if got := resp.Header.Values("Set-Cookie"); !slices.Equal(got, []string{
		"a=1; Path=/app/notes/", "b=2; Path=/app/notes/sub; HttpOnly", "f=6; Path=/app/notes",
	}) {
		t.Fatalf("cookies %q", got)
	}
	if resp.Header.Get("Service-Worker-Allowed") != "" || resp.Header.Get("Clear-Site-Data") != "" {
		t.Fatalf("headers reaching past the prefix kept: %v", resp.Header)
	}
	// The app knows its base path: its redirects are passed as they are.
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/app/notes/next" {
		t.Fatalf("redirect %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestPathEntryAnswersWhatItCannotServe(t *testing.T) {
	h := newPathHarness(t, nil)
	for _, tc := range []struct {
		name, path string
		status     int
		text       string
	}{
		{"bare name", "/app/notes?x=1", http.StatusPermanentRedirect, ""},
		{"unknown instance", "/app/nobody/", http.StatusNotFound, "no such app instance"},
		{"instance in entry mode port", "/app/" + testName + "/", http.StatusNotFound, "no such app instance"},
		{"no instance name", "/app/", http.StatusNotFound, "no such app instance"},
		{"not an instance name", "/app/No_Way/", http.StatusNotFound, "no such app instance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := h.get(tc.path, nil)
			text := body(t, resp)
			if resp.StatusCode != tc.status || !strings.Contains(text, tc.text) {
				t.Fatalf("status %d body %q", resp.StatusCode, text)
			}
		})
	}
	resp := h.get("/app/notes?x=1", nil)
	resp.Body.Close()
	if resp.Header.Get("Location") != "/app/notes/?x=1" {
		t.Fatalf("redirect to %q", resp.Header.Get("Location"))
	}
	if len(h.tunnel.calls()) != 0 {
		t.Fatal("refused requests reached a node")
	}

	// Known but not running.
	h.instances.setName(pathInstance(false))
	resp = h.get("/app/notes/", nil)
	if text := body(t, resp); resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(text, "not running") || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("stopped: %d %q", resp.StatusCode, text)
	}
	// Running, its node's data lane away: retry.
	h.instances.setName(pathInstance(true))
	h.tunnel.fail(fmt.Errorf("%w: node %s data lane did not reattach", tunnelerr.ErrDataLaneUnavailable, testNode))
	resp = h.get("/app/notes/", nil)
	if text := body(t, resp); resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(text, "reconnecting") || resp.Header.Get("Retry-After") != "2" {
		t.Fatalf("data lane away: %d %q", resp.StatusCode, text)
	}
	// Anything else on the way: the app cannot be reached.
	h.tunnel.fail(errTunnel)
	resp = h.get("/app/notes/", nil)
	if text := body(t, resp); resp.StatusCode != http.StatusBadGateway || !strings.Contains(text, "cannot be reached") {
		t.Fatalf("unreachable: %d %q", resp.StatusCode, text)
	}
}

// Server-sent events reach the browser as the app writes them.
func TestPathEntryStreamsUnbuffered(t *testing.T) {
	release := make(chan struct{})
	h := newPathHarness(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "data: second\n\n")
	}))
	defer close(release)
	resp := h.get("/app/notes/events", nil)
	defer resp.Body.Close()
	got := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(resp.Body).ReadString('\n')
		got <- line
	}()
	select {
	case line := <-got:
		if line != "data: first\n" {
			t.Fatalf("first event %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first event was held back until the stream ended")
	}
}

// A WebSocket upgrade passes through with the console's cookie stripped and
// the identity attached; the upgraded connection echoes both ways.
func TestPathEntryPassesWebSocketUpgrades(t *testing.T) {
	h := newPathHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/notes/ws" || r.Header.Get("Upgrade") != "websocket" || r.Header.Get("Cookie") != "" || r.Header.Get(IdentityHeader) == "" {
			http.Error(w, "bad upgrade", http.StatusBadRequest)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSet-Cookie: gpuworks_session=x\r\n\r\n")
		_ = rw.Flush()
		line, err := rw.ReadString('\n')
		if err != nil {
			return
		}
		_, _ = rw.WriteString("echo " + line)
		_ = rw.Flush()
	}))
	conn, err := net.Dial("tcp", strings.TrimPrefix(h.console.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(conn, "GET /app/notes/ws HTTP/1.1\r\nHost: console\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nCookie: gpuworks_session=console\r\n\r\n")
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if resp.Header.Get("Set-Cookie") != "" {
		t.Fatal("the upgrade response set a platform cookie")
	}
	fmt.Fprint(conn, "ping\n")
	if line, err := br.ReadString('\n'); err != nil || line != "echo ping\n" {
		t.Fatalf("echo %q %v", line, err)
	}
}
