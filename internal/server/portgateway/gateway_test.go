package portgateway

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// site is one container with port 8888, whose program is backend.
type site struct {
	mu      sync.Mutex
	public  bool
	hash    string // of its password
	gone    bool
	logins  map[string]bool
	broken  error // what every question is answered with
	refuses error // what connecting is answered with
	backend string
}

func (s *site) set(f func()) { s.mu.Lock(); defer s.mu.Unlock(); f() }

func (s *site) Guard(_ context.Context, t Target) (Guard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken == nil && (s.gone || t != target) {
		return Guard{}, ErrNotFound
	}
	return Guard{Public: s.public, PasswordHash: s.hash}, s.broken
}

func (s *site) Behind(_ context.Context, entry int) (Target, error) { return target, nil }

func (s *site) Admit(_ context.Context, login string, _ Target) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken == nil && !s.logins[login] {
		return ErrDenied
	}
	return s.broken
}

func (s *site) Open(ctx context.Context, _ Target) (net.Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refuses != nil {
		return nil, s.refuses
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", s.backend)
}

var target = Target{Container: "cc-0123456789ab", Port: 8888}

const host = "8888-cc-0123456789ab.apps.example.com"

// program tells what it was asked, and echoes after an upgrade.
func program(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") != "" {
		c, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		_ = rw.Flush()
		_, _ = io.Copy(c, rw)
		return
	}
	w.Header().Add("Set-Cookie", "theirs=1")
	w.Header().Add("Set-Cookie", "gpuworks_session=stolen")
	w.Header().Add("Set-Cookie", "__Host-gpuworks_port_x=planted")
	w.Header().Set("Strict-Transport-Security", "max-age=1")
	w.Header().Set("Clear-Site-Data", `"cookies"`)
	_, _ = fmt.Fprintf(w, "host=%s path=%s cookie=%s proto=%s", r.Host, r.URL.RequestURI(), r.Header.Get("Cookie"), r.Header.Get("X-Forwarded-Proto"))
}

func start(t *testing.T, change ...func(*Config)) (*site, *Gateway, *httptest.Server) {
	t.Helper()
	backend := httptest.NewServer(http.HandlerFunc(program))
	t.Cleanup(backend.Close)
	s := &site{public: true, logins: map[string]bool{"ann": true}, backend: backend.Listener.Addr().String()}
	cfg := Config{Access: s, Keys: NewKeys("master"), Domain: "apps.example.com"}
	for _, f := range change {
		f(&cfg)
	}
	g := New(cfg)
	console := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "console") })
	front := httptest.NewServer(g.Wrap(console))
	t.Cleanup(front.Close)
	return s, g, front
}

type sent struct {
	method, host, path, cookie, origin, body string
}

func send(t *testing.T, front *httptest.Server, q sent) (*http.Response, string) {
	t.Helper()
	if q.method == "" {
		q.method = "GET"
	}
	if q.host == "" {
		q.host = host
	}
	req, err := http.NewRequest(q.method, front.URL+q.path, strings.NewReader(q.body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = q.host
	for name, value := range map[string]string{"Cookie": q.cookie, "Origin": q.origin} {
		if value != "" {
			req.Header.Set(name, value)
		}
	}
	if q.body != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func enter(t *testing.T, front *httptest.Server, ticket string) (*http.Response, string) {
	t.Helper()
	// The console's page posts it, from its own origin.
	resp, body := send(t, front, sent{method: "POST", path: EnterPath, origin: "https://gpu.example.com", body: url.Values{TicketField: {ticket}}.Encode()})
	if resp.StatusCode != http.StatusSeeOther {
		return resp, body
	}
	cookie, _, _ := strings.Cut(resp.Header.Get("Set-Cookie"), ";")
	return resp, cookie
}

func TestHostNamesOfPortsAndTheConsole(t *testing.T) {
	s, _, front := start(t)
	for name, want := range map[string]struct {
		status int
		body   string
	}{
		host:                                     {200, "host=" + host},
		strings.ToUpper(host) + ":8443":          {200, "host="},
		"gpu.example.com":                        {200, "console"},
		"apps.example.com":                       {200, "console"},
		"8889-cc-0123456789ab.apps.example.com":  {404, "no open port"},
		"08888-cc-0123456789ab.apps.example.com": {200, "console"},
		// The console may have a name under the domain itself.
		"x.apps.example.com": {200, "console"},
	} {
		if resp, body := send(t, front, sent{host: name, path: "/a?b=c"}); resp.StatusCode != want.status || !strings.Contains(body, want.body) {
			t.Errorf("%s: %d %s, want %d %s", name, resp.StatusCode, body, want.status, want.body)
		}
	}
	s.set(func() { s.gone = true })
	if resp, _ := send(t, front, sent{}); resp.StatusCode != 404 {
		t.Errorf("a stopped container: %d", resp.StatusCode)
	}
}

func TestNeitherSideSeesThePlatformsCookies(t *testing.T) {
	_, _, front := start(t, func(c *Config) { c.HTTPS = true })
	resp, body := send(t, front, sent{path: "/a%2Fb?q=1", cookie: "mine=1; gpuworks_session=secret; gpuworks-experience-session=secret; __Host-gpuworks_port_x=secret; GPUWORKS_X=secret"})
	if body != "host="+host+" path=/a%2Fb?q=1 cookie=mine=1 proto=https" {
		t.Errorf("the program saw %q", body)
	}
	if got := resp.Header.Values("Set-Cookie"); len(got) != 1 || got[0] != "theirs=1" {
		t.Errorf("Set-Cookie = %q", got)
	}
	for _, h := range []string{"Strict-Transport-Security", "Clear-Site-Data"} {
		if resp.Header.Get(h) != "" {
			t.Errorf("%s reaches the browser", h)
		}
	}
}

func TestAPrivatePortTakesATicketOnce(t *testing.T) {
	s, g, front := start(t)
	s.set(func() { s.public = false })
	if resp, body := send(t, front, sent{}); resp.StatusCode != 403 || !strings.Contains(body, "private") {
		t.Fatalf("without signing in: %d %s", resp.StatusCode, body)
	}
	ticket := g.cfg.Keys.Ticket(target, "ann")
	resp, cookie := enter(t, front, ticket)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" || !strings.Contains(resp.Header.Get("Set-Cookie"), "HttpOnly; SameSite=Lax") {
		t.Fatalf("entering: %d %v", resp.StatusCode, resp.Header)
	}
	if resp, body := send(t, front, sent{cookie: cookie + "; mine=1"}); resp.StatusCode != 200 || !strings.Contains(body, "cookie=mine=1 ") {
		t.Fatalf("signed in: %d %s", resp.StatusCode, body)
	}
	if resp, _ := send(t, front, sent{cookie: cookie, origin: "http://" + host, method: "POST"}); resp.StatusCode != 200 {
		t.Errorf("the program's own page: %d", resp.StatusCode)
	}
	for _, origin := range []string{"http://9999-cc-ffffffffffff.apps.example.com", "null"} {
		if resp, _ := send(t, front, sent{cookie: cookie, origin: origin, method: "POST"}); resp.StatusCode != 403 {
			t.Errorf("a page of %s: %d", origin, resp.StatusCode)
		}
	}

	expired := NewKeys("master")
	expired.now = func() time.Time { return time.Now().Add(-ticketLife - time.Second) }
	_, value, _ := strings.Cut(cookie, "=")
	for name, bad := range map[string]string{
		"used":                ticket,
		"expired":             expired.Ticket(target, "ann"),
		"another port's":      g.cfg.Keys.Ticket(Target{target.Container, 9999}, "ann"),
		"another site's":      NewKeys("other").Ticket(target, "ann"),
		"a cookie":            value,
		"who may not (Admit)": g.cfg.Keys.Ticket(target, "bob"),
		"nothing":             "",
	} {
		if resp, _ := enter(t, front, bad); resp.StatusCode != 403 || resp.Header.Get("Set-Cookie") != "" {
			t.Errorf("a ticket that is %s: %d", name, resp.StatusCode)
		}
	}
	if resp, _ := send(t, front, sent{path: EnterPath + "?ticket=" + g.cfg.Keys.Ticket(target, "ann")}); resp.StatusCode != 405 {
		t.Errorf("a ticket in the address: %d", resp.StatusCode)
	}

	s.set(func() { s.logins["ann"] = false })
	if resp, _ := send(t, front, sent{cookie: cookie}); resp.StatusCode != 403 {
		t.Errorf("after the login ended: %d", resp.StatusCode)
	}
	s.set(func() { s.broken = errors.New("database") })
	if resp, _ := send(t, front, sent{cookie: cookie}); resp.StatusCode != 503 {
		t.Errorf("unanswered check: %d", resp.StatusCode)
	}
}

// upgrade opens an echoing connection through front.
func upgrade(t *testing.T, front *httptest.Server, cookie string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", front.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = fmt.Fprintf(c, "GET /ws HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: echo\r\nOrigin: http://%s\r\nCookie: %s\r\n\r\n", host, host, cookie)
	r := bufio.NewReader(c)
	resp, err := http.ReadResponse(r, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade: %v %v", resp, err)
	}
	_, _ = io.WriteString(c, "ping\n")
	if line, err := r.ReadString('\n'); err != nil || line != "ping\n" {
		t.Fatalf("echo %q %v", line, err)
	}
	return c, r
}

func TestAnOpenConnectionEndsWithItsPermission(t *testing.T) {
	for name, withdraw := range map[string]func(*site){
		"the login ended":       func(s *site) { s.logins["ann"] = false },
		"the container stopped": func(s *site) { s.gone = true },
	} {
		t.Run(name, func(t *testing.T) {
			s, g, front := start(t)
			s.set(func() { s.public = false })
			_, cookie := enter(t, front, g.cfg.Keys.Ticket(target, "ann"))
			c, r := upgrade(t, front, cookie)

			s.set(func() { s.broken = errors.New("database") })
			g.Recheck(t.Context(), "")
			s.set(func() { s.broken = nil })
			g.Recheck(t.Context(), "cc-ffffffffffff")
			_, _ = io.WriteString(c, "still\n")
			if line, err := r.ReadString('\n'); err != nil || line != "still\n" {
				t.Fatalf("ended without reason: %q %v", line, err)
			}
			s.set(func() { withdraw(s) })
			g.Recheck(t.Context(), target.Container)
			if _, err := r.ReadByte(); err == nil || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("still open: %v", err)
			}
		})
	}
	t.Run("made private", func(t *testing.T) {
		s, g, front := start(t)
		_, r := upgrade(t, front, "")
		s.set(func() { s.public = false })
		g.Recheck(t.Context(), "")
		if _, err := r.ReadByte(); err != io.EOF {
			t.Fatalf("still open: %v", err)
		}
	})
}

func TestTooManyRequestsToOneContainer(t *testing.T) {
	_, g, front := start(t, func(c *Config) { c.PerContainer = 1 })
	c, _ := upgrade(t, front, "")
	if resp, _ := send(t, front, sent{}); resp.StatusCode != 503 {
		t.Errorf("over the limit: %d", resp.StatusCode)
	}
	_ = c.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		g.underWay.mu.Lock()
		left := len(g.underWay.of)
		g.underWay.mu.Unlock()
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the closed connection still counts")
		}
	}
	if resp, _ := send(t, front, sent{}); resp.StatusCode != 200 {
		t.Errorf("after it closed: %d", resp.StatusCode)
	}
}

func TestWhatTheBrowserIsToldWhenTheProgramDoesNotAnswer(t *testing.T) {
	for err, want := range map[error]struct {
		status int
		text   string
	}{
		fmt.Errorf("x: %w", ErrNothingListens): {502, "nothing listens"},
		fmt.Errorf("x: %w", ErrRetry):          {503, "for a moment"},
		errors.New("internal detail"):          {502, "did not answer"},
	} {
		s, _, front := start(t)
		s.set(func() { s.refuses = err })
		resp, body := send(t, front, sent{})
		if resp.StatusCode != want.status || !strings.Contains(body, want.text) || strings.Contains(body, "internal") {
			t.Errorf("%v: %d %s", err, resp.StatusCode, body)
		}
	}
}
