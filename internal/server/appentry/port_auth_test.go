package appentry

import (
	"bytes"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/apps"
)

func TestIssueTicketBuildsTheEntryURLFromTheConsoleOrigin(t *testing.T) {
	h := newHarness(t, nil)
	for origin, wantHost := range map[string]string{
		"https://gpu.example.com:8800": "gpu.example.com",
		"http://192.0.2.10:8800/":      "192.0.2.10",
		"https://[fd00::1]:8800":       "[fd00::1]",
		"https://gpu.example.com":      "gpu.example.com",
	} {
		raw, err := h.svc.IssueTicket(TicketRequest{InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: origin, SessionHash: testSession, UserID: 7})
		if err != nil {
			t.Fatalf("%s: %v", origin, err)
		}
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		scheme := strings.SplitN(origin, ":", 2)[0]
		if u.Scheme != scheme || u.Host != wantHost+":"+strconv.Itoa(h.port) || u.Path != "/" || len(u.Query()) != 1 || len(u.Query().Get(TicketParam)) < 40 {
			t.Fatalf("%s: url = %s", origin, raw)
		}
	}
	for name, req := range map[string]TicketRequest{
		"port outside apps_listen": {InstanceID: testInst, EntryPort: 1, ConsoleOrigin: testConsole, SessionHash: testSession, UserID: 7},
		"no user":                  {InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: testConsole, SessionHash: testSession},
		"no instance":              {EntryPort: h.port, ConsoleOrigin: testConsole, SessionHash: testSession},
		"no session":               {InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: testConsole},
		"no origin":                {InstanceID: testInst, EntryPort: h.port, SessionHash: testSession},
		"ftp origin":               {InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: "ftp://h:1", SessionHash: testSession},
		"origin with path":         {InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: "https://h:1/console", SessionHash: testSession},
		"origin with query":        {InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: "https://h:1?x=1", SessionHash: testSession},
		"origin with user":         {InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: "https://u:p@h:1", SessionHash: testSession},
	} {
		if _, err := h.svc.IssueTicket(req); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	empty := h.newService(nil)
	if _, err := empty.IssueTicket(TicketRequest{InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: testConsole, SessionHash: testSession, UserID: 7}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("unconfigured entry: %v", err)
	}
}

func TestNewRejectsIncompleteOptions(t *testing.T) {
	h := newHarness(t, nil)
	key, ids := bytes.Repeat([]byte("k"), 32), NewIdentityKeys(testMaster)
	for name, o := range map[string]Options{
		"no instances": {Tunneler: h.tunnel, Sessions: h.sessions, Key: key, Identity: ids, CookieTTL: time.Hour},
		"no tunneler":  {Instances: h.instances, Sessions: h.sessions, Key: key, Identity: ids, CookieTTL: time.Hour},
		"no sessions":  {Instances: h.instances, Tunneler: h.tunnel, Key: key, Identity: ids, CookieTTL: time.Hour},
		"short key":    {Instances: h.instances, Tunneler: h.tunnel, Sessions: h.sessions, Key: key[:16], Identity: ids, CookieTTL: time.Hour},
		"no identity":  {Instances: h.instances, Tunneler: h.tunnel, Sessions: h.sessions, Key: key, CookieTTL: time.Hour},
		"no lifetime":  {Instances: h.instances, Tunneler: h.tunnel, Sessions: h.sessions, Key: key, Identity: ids},
	} {
		if _, err := New(o); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestRedeemSetsTheEntryCookieAndRedirectsWithoutTheTicket(t *testing.T) {
	h := newHarness(t, nil)
	ticket := h.ticket()
	resp := h.get("/reports/a%20b?x=1&" + TicketParam + "=" + url.QueryEscape(ticket) + "&y=%2F")
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/reports/a%20b?x=1&y=%2F" {
		t.Fatalf("location %q", got)
	}
	if resp.Header.Get("Referrer-Policy") != "no-referrer" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("redirect headers %v", resp.Header)
	}
	var c *http.Cookie
	for _, x := range resp.Cookies() {
		if x.Name == "gpuworks_app_"+testInst {
			c = x
		}
	}
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Secure || c.MaxAge != int((7*24*time.Hour)/time.Second) {
		t.Fatalf("cookie %+v", c)
	}
	if strings.Contains(c.Value, ticket) {
		t.Fatal("cookie carries the ticket")
	}
	// The cookie opens the application.
	if got := body(t, h.get("/reports", c)); got != "app:/reports" {
		t.Fatalf("proxied body %q", got)
	}
	if calls := h.tunnel.calls(); len(calls) != 1 || calls[0] != testNode+"→127.0.0.1:41001" {
		t.Fatalf("tunnel calls %v", calls)
	}
	// One time only: a second redemption without the cookie is refused.
	resp = h.get("/?" + TicketParam + "=" + url.QueryEscape(ticket))
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body(t, resp), "请从控制台重新打开此应用") {
		t.Fatalf("reused ticket status %d", resp.StatusCode)
	}
	// Reloading the URL the console handed out, with the cookie already set,
	// lands on the application.
	resp = h.get("/?"+TicketParam+"="+url.QueryEscape(ticket), c)
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
		t.Fatalf("reload with cookie: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestRedeemRefusesExpiredForeignAndOrphanedTickets(t *testing.T) {
	h := newHarness(t, nil)
	redeem := func(ticket string) int {
		resp := h.get("/?" + TicketParam + "=" + url.QueryEscape(ticket))
		resp.Body.Close()
		return resp.StatusCode
	}
	// Expired.
	ticket := h.ticket()
	h.clock.advance(TicketTTL)
	if got := redeem(ticket); got != http.StatusUnauthorized {
		t.Fatalf("expired ticket: %d", got)
	}
	// Signed for another instance's port.
	h.instances.setPort(h.port+1, apps.EntryTarget{ID: "app-other0000000", Name: "other", NodeUUID: testNode, WebPort: 1, Generation: 1, Mode: apps.EntryPort, Running: true})
	raw, err := h.svc.IssueTicket(TicketRequest{InstanceID: "app-other0000000", EntryPort: h.port + 1, ConsoleOrigin: testConsole, SessionHash: testSession, UserID: 7})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	if got := redeem(u.Query().Get(TicketParam)); got != http.StatusUnauthorized {
		t.Fatalf("foreign ticket: %d", got)
	}
	// The session that asked for it logged out meanwhile.
	ticket = h.ticket()
	h.sessions.set(testSession, nil)
	if got := redeem(ticket); got != http.StatusUnauthorized {
		t.Fatalf("orphaned ticket: %d", got)
	}
	// The session is now another user's, or its user is no longer an
	// administrator.
	for _, u := range []User{{ID: 8, Username: "bob", Role: "admin"}, {ID: 7, Username: "alice", Role: "user"}} {
		h.clock.advance(SessionCacheTTL)
		ticket = h.ticket()
		h.sessions.set(testSession, &u)
		if got := redeem(ticket); got != http.StatusUnauthorized {
			t.Fatalf("ticket of a session now %+v: %d", u, got)
		}
	}
	// Made up.
	if got := redeem("not-a-ticket"); got != http.StatusUnauthorized {
		t.Fatalf("made-up ticket: %d", got)
	}
	if len(h.tunnel.calls()) != 0 {
		t.Fatal("refused requests reached the application")
	}
}

func TestTicketTableIsBoundedAndSweepsExpiredTickets(t *testing.T) {
	h := newHarness(t, nil)
	req := TicketRequest{InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: testConsole, SessionHash: testSession, UserID: 7}
	for i := 0; i < MaxTickets; i++ {
		if _, err := h.svc.IssueTicket(req); err != nil {
			t.Fatalf("ticket %d: %v", i, err)
		}
	}
	if _, err := h.svc.IssueTicket(req); !errors.Is(err, ErrTicketsFull) {
		t.Fatalf("full table: %v", err)
	}
	h.clock.advance(TicketTTL)
	if _, err := h.svc.IssueTicket(req); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if n := h.svc.tickets.size(); n != 1 {
		t.Fatalf("table holds %d tickets after the sweep", n)
	}
	// The periodic sweep also runs while the table is far from full.
	h.clock.advance(TicketTTL)
	if _, err := h.svc.IssueTicket(req); err != nil {
		t.Fatal(err)
	}
	if n := h.svc.tickets.size(); n != 1 {
		t.Fatalf("table holds %d tickets after the periodic sweep", n)
	}
}

func TestEntryCookieIsBoundToInstanceGenerationSessionAndTime(t *testing.T) {
	h := newHarness(t, nil)
	c := h.login()
	status := func(cookies ...*http.Cookie) int {
		resp := h.get("/", cookies...)
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := status(c); got != http.StatusOK {
		t.Fatalf("valid cookie: %d", got)
	}
	if got := status(); got != http.StatusUnauthorized {
		t.Fatalf("no cookie: %d", got)
	}
	// The console session alone does not open the application.
	if got := status(&http.Cookie{Name: "gpuworks_session", Value: "console"}); got != http.StatusUnauthorized {
		t.Fatalf("console cookie: %d", got)
	}

	payload, sig, _ := strings.Cut(c.Value, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(payload)
	forged := base64.RawURLEncoding.EncodeToString(bytes.Replace(raw, []byte(`"g":1`), []byte(`"g":2`), 1)) + "." + sig
	badSig := payload + "." + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	for name, value := range map[string]string{"payload edited": forged, "signature replaced": badSig, "garbage": "x", "no signature": payload} {
		if got := status(&http.Cookie{Name: c.Name, Value: value}); got != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, got)
		}
	}
	// Another server's key.
	other, _ := New(Options{Instances: h.instances, Tunneler: h.tunnel, Sessions: h.sessions, Key: bytes.Repeat([]byte("z"), 32), Identity: NewIdentityKeys(testMaster), CookieTTL: time.Hour, Now: h.clock.now})
	g, _ := h.svc.verify(c.Value, h.clock.now())
	if got := status(&http.Cookie{Name: c.Name, Value: other.sign(g)}); got != http.StatusUnauthorized {
		t.Fatalf("foreign key: %d", got)
	}

	// The cookie of one instance does not open another, even renamed.
	h.instances.setPort(h.port, apps.EntryTarget{ID: "app-other0000000", Name: "other", NodeUUID: testNode, WebPort: testWebPort, Generation: 1, Mode: apps.EntryPort, Running: true})
	if got := status(&http.Cookie{Name: "gpuworks_app_app-other0000000", Value: c.Value}); got != http.StatusUnauthorized {
		t.Fatalf("cross-instance cookie: %d", got)
	}
	// A rebuilt instance invalidates its cookies.
	h.instances.setPort(h.port, portInstance(2, true))
	if got := status(c); got != http.StatusUnauthorized {
		t.Fatalf("old generation: %d", got)
	}
	h.instances.setPort(h.port, portInstance(1, true))
	if got := status(c); got != http.StatusOK {
		t.Fatalf("restored: %d", got)
	}
	// Logging out of the console closes the application once the cached
	// answer runs out.
	h.sessions.set(testSession, nil)
	if got := status(c); got != http.StatusOK {
		t.Fatalf("cached session answer not used: %d", got)
	}
	h.clock.advance(SessionCacheTTL)
	if got := status(c); got != http.StatusUnauthorized {
		t.Fatalf("logged-out session: %d", got)
	}
	// And the cookie's own lifetime ends it too.
	h.sessions.set(testSession, &testAdmin)
	h.clock.advance(7 * 24 * time.Hour)
	if got := status(c); got != http.StatusUnauthorized {
		t.Fatalf("expired cookie: %d", got)
	}
}

func TestSessionAnswersAreCachedBriefly(t *testing.T) {
	h := newHarness(t, nil)
	c := h.login()
	before := h.sessions.callCount()
	for i := 0; i < 5; i++ {
		resp := h.get("/", c)
		resp.Body.Close()
	}
	if got := h.sessions.callCount() - before; got != 0 {
		t.Fatalf("session asked %d times within the cache window", got)
	}
	h.clock.advance(SessionCacheTTL)
	resp := h.get("/", c)
	resp.Body.Close()
	if got := h.sessions.callCount() - before; got != 1 {
		t.Fatalf("session asked %d times after the window", got)
	}
}

func TestPortsWithoutARunningInstanceAnswer404(t *testing.T) {
	h := newHarness(t, nil)
	c := h.login()
	h.instances.setPort(h.port, portInstance(1, false))
	resp := h.get("/", c)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body(t, resp), "No running app") {
		t.Fatalf("stopped instance: %d", resp.StatusCode)
	}
	h.instances.mu.Lock()
	delete(h.instances.byPort, h.port)
	h.instances.mu.Unlock()
	resp = h.get("/?"+TicketParam+"=x", c)
	if resp.StatusCode != http.StatusNotFound || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("unassigned port: %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestWithoutTicketCannotRedirectOffHost(t *testing.T) {
	for _, tc := range []struct {
		u    url.URL
		want string
	}{
		{url.URL{Path: "//evil.example/x", RawQuery: "gpuworks_ticket=t"}, "/evil.example/x"},
		{url.URL{Path: "/\\evil.example", RawQuery: "gpuworks_ticket=t&a=b"}, "/%5Cevil.example?a=b"},
		{url.URL{Path: "/\\evil.example", RawPath: "/\\evil.example", RawQuery: "gpuworks_ticket=t"}, "/%5Cevil.example"},
		{url.URL{RawQuery: "gpuworks_ticket=t"}, "/"},
		{url.URL{Path: "/a", RawQuery: "gpuworks%5Fticket=t&b"}, "/a?b"},
	} {
		if got := withoutTicket(&tc.u); got != tc.want {
			t.Errorf("%s → %q, want %q", tc.u.String(), got, tc.want)
		}
	}
	// The same through the server, which takes the path as sent.
	h := newHarness(t, nil)
	resp := h.get("//evil.example/x?" + TicketParam + "=" + url.QueryEscape(h.ticket()))
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusFound || strings.HasPrefix(loc, "//") {
		t.Fatalf("redirect %d %q", resp.StatusCode, loc)
	}
}

// The console opens an app's chosen view by putting its path on the ticket
// URL (/studio/, /dashboard); redeeming sends the browser to the same path
// and query without the ticket, whatever the path.
func TestRedeemLandsOnTheViewPathWithItsQuery(t *testing.T) {
	h := newHarness(t, nil)
	for _, tc := range []struct{ name, target, want string }{
		{"studio", "/studio/?lang=zh&model=m&%s", "/studio/?lang=zh&model=m"},
		{"ticket first", "/studio/?%s&lang=zh&model=m", "/studio/?lang=zh&model=m"},
		{"classic", "/dashboard?%s&lang=en", "/dashboard?lang=en"},
		{"only the ticket", "/dashboard?%s", "/dashboard"},
		{"protocol-relative", "//evil.com/x?%s", "/evil.com/x"},
		{"backslash", "/\\evil.com/x?%s", "/%5Cevil.com/x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := h.get(strings.Replace(tc.target, "%s", TicketParam+"="+url.QueryEscape(h.ticket()), 1))
			resp.Body.Close()
			loc := resp.Header.Get("Location")
			if resp.StatusCode != http.StatusFound || loc != tc.want || !strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//") {
				t.Fatalf("redirect %d %q, want %q", resp.StatusCode, loc, tc.want)
			}
		})
	}
}

func TestAccessLogOmitsTheTicket(t *testing.T) {
	h := newHarness(t, nil)
	ticket := h.ticket()
	resp := h.get("/start?" + TicketParam + "=" + url.QueryEscape(ticket))
	resp.Body.Close()
	logs := h.logs.String()
	if strings.Contains(logs, ticket) || strings.Contains(logs, TicketParam) {
		t.Fatalf("ticket logged: %s", logs)
	}
	if !strings.Contains(logs, "path=/start") || !strings.Contains(logs, "status=302") || !strings.Contains(logs, "instance="+testInst) {
		t.Fatalf("access record missing: %s", logs)
	}
}
