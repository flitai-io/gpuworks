package appentry

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProxyKeepsPlatformCookiesAwayFromTheApplication(t *testing.T) {
	seen := make(chan http.Header, 1)
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		w.Header().Add("Set-Cookie", "gpuworks_session=stolen; Path=/")
		w.Header().Add("Set-Cookie", "GPUWORKS_APP_x=1")
		w.Header().Add("Set-Cookie", "app_pref=dark; Path=/")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		_, _ = w.Write([]byte("ok"))
	}))
	c := h.login()
	resp := h.get("/page", c,
		&http.Cookie{Name: "gpuworks_session", Value: "console-secret"},
		&http.Cookie{Name: "app_pref", Value: "light"},
		&http.Cookie{Name: "gpuworks_app_app-other0000000", Value: "other"})
	if got := body(t, resp); got != "ok" || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %q", resp.StatusCode, got)
	}
	up := <-seen
	if got := up.Values("Cookie"); len(got) != 1 || got[0] != "app_pref=light" {
		t.Fatalf("upstream cookies %q", got)
	}
	if up.Get("X-Forwarded-Proto") != "http" || up.Get("X-Forwarded-Host") == "" || up.Get("X-Forwarded-For") != "127.0.0.1" {
		t.Fatalf("forwarded headers %v", up)
	}
	// The entry says who is asking, signed with the instance's secret.
	id, err := VerifyIdentity(up.Get(IdentityHeader), NewIdentityKeys(testMaster).Secret(testInst), h.clock.now())
	if err != nil || id.UserID != testAdmin.ID || id.Username != "alice" || id.Role != "admin" || id.Instance != testName {
		t.Fatalf("identity %+v, %v", id, err)
	}
	var names []string
	for _, ck := range resp.Cookies() {
		names = append(names, ck.Name)
	}
	if !slices.Equal(names, []string{"app_pref"}) {
		t.Fatalf("cookies reaching the browser: %v", names)
	}
	if resp.Header.Get("X-Frame-Options") != "" {
		t.Fatal("X-Frame-Options kept")
	}
	if got := resp.Header.Values("Content-Security-Policy"); !slices.Equal(got, []string{"default-src 'self'", "frame-ancestors 'self' " + testConsole}) {
		t.Fatalf("CSP %q", got)
	}
}

func TestProxyKeepsTheBrowsersHost(t *testing.T) {
	hosts := make(chan string, 1)
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hosts <- r.Host
		w.WriteHeader(http.StatusNoContent)
	}))
	c := h.login()
	resp := h.get("/", c)
	resp.Body.Close()
	if got := <-hosts; got != fmt.Sprintf("127.0.0.1:%d", h.port) {
		t.Fatalf("upstream host %q", got)
	}
	// Without an upstream policy the entry still sets its own.
	if got := resp.Header.Values("Content-Security-Policy"); !slices.Equal(got, []string{"frame-ancestors 'self' " + testConsole}) {
		t.Fatalf("CSP %q", got)
	}
}

func TestProxyStreamsServerSentEventsUnbuffered(t *testing.T) {
	release := make(chan struct{})
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "data: second\n\n")
	}))
	defer close(release)
	c := h.login()
	resp := h.get("/events", c)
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

func TestProxyPassesWebSocketUpgrades(t *testing.T) {
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "websocket" || r.Header.Get("Cookie") != "" {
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
	c := h.login()
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", h.port))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nCookie: %s=%s; gpuworks_session=console\r\n\r\n", h.port, c.Name, c.Value)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if resp.Header.Get("Set-Cookie") != "" {
		t.Fatal("upgrade response set a platform cookie")
	}
	fmt.Fprint(conn, "ping\n")
	line, err := br.ReadString('\n')
	if err != nil || line != "echo ping\n" {
		t.Fatalf("echo %q %v", line, err)
	}
	if !strings.Contains(h.logs.String(), "status=101") {
		// The access record is written when the handler returns, after the
		// upgraded connection closes; give it that chance.
		conn.Close()
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(h.logs.String(), "status=101") && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !strings.Contains(h.logs.String(), "status=101") {
			t.Fatalf("upgrade not logged as 101: %s", h.logs.String())
		}
	}
}

func TestProxyReportsAnUnreachableApplication(t *testing.T) {
	h := newHarness(t, nil)
	c := h.login()
	h.tunnel.fail(errTunnel)
	resp := h.get("/", c)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body(t, resp), "无法连接到应用") {
		t.Fatalf("tunnel failure: %d", resp.StatusCode)
	}
	if !strings.Contains(h.logs.String(), "node is offline") {
		t.Fatalf("tunnel error not logged: %s", h.logs.String())
	}
}

func TestProxyReportsAnUpstreamThatHangsUp(t *testing.T) {
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mid" {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "partial")
			w.(http.Flusher).Flush()
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			conn.Close()
		}
	}))
	c := h.login()
	resp := h.get("/", c)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("hang-up before headers: %d", resp.StatusCode)
	}
	resp.Body.Close()
	// After the headers the browser sees a truncated body.
	resp = h.get("/mid", c)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || err == nil || string(data) != "partial" {
		t.Fatalf("hang-up mid-body: %d %q %v", resp.StatusCode, data, err)
	}
}

func TestStripPlatformCookiesAcrossHeaderLines(t *testing.T) {
	h := http.Header{}
	h.Add("Cookie", "a=1; gpuworks_session=s")
	h.Add("Cookie", " Gpuworks_app_x=2 ;b=2;;")
	stripPlatformCookies(h, isPlatform)
	if got := h.Values("Cookie"); !slices.Equal(got, []string{"a=1; b=2"}) {
		t.Fatalf("cookies %q", got)
	}
	h = http.Header{"Cookie": {"gpuworks_session=s"}}
	stripPlatformCookies(h, isPlatform)
	if _, ok := h["Cookie"]; ok {
		t.Fatal("empty Cookie header kept")
	}
}

// Without a console origin no other origin may frame the entry; the app's
// own pages may still frame each other.
func TestFilterResponseHeadersWithoutAConsoleOriginLetsOnlyTheAppFrameItself(t *testing.T) {
	h := http.Header{"Content-Security-Policy": {"frame-ancestors *"}}
	filterPortResponse(h, "", isPlatform)
	if got := h.Values("Content-Security-Policy"); !slices.Equal(got, []string{"frame-ancestors 'self'"}) {
		t.Fatalf("CSP %q", got)
	}
}
