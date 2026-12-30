package portgateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

func hashed(t *testing.T, password string) string {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// tell posts password from the gateway's own page and is the answer with the
// cookie it sets.
func tell(t *testing.T, front *httptest.Server, password string) (*http.Response, string, string) {
	t.Helper()
	resp, body := send(t, front, sent{method: "POST", path: EnterPath, origin: "http://" + host, body: url.Values{passwordField: {password}}.Encode()})
	cookie, _, _ := strings.Cut(resp.Header.Get("Set-Cookie"), ";")
	return resp, body, cookie
}

func TestAPortWithAPassword(t *testing.T) {
	s, g, front := start(t)
	s.set(func() { s.public, s.hash = false, hashed(t, "open sesame") })
	if resp, body := send(t, front, sent{}); resp.StatusCode != 403 || !strings.Contains(body, `type="password"`) {
		t.Fatalf("a stranger is not asked: %d %s", resp.StatusCode, body)
	}
	if resp, body, cookie := tell(t, front, "open says me"); resp.StatusCode != 403 || cookie != "" || !strings.Contains(body, "not right") || !strings.Contains(body, `type="password"`) {
		t.Fatalf("a wrong password: %d %q %s", resp.StatusCode, cookie, body)
	}
	resp, _, cookie := tell(t, front, "open sesame")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" || cookie == "" {
		t.Fatalf("the password: %d %v", resp.StatusCode, resp.Header)
	}
	if resp, body := send(t, front, sent{cookie: cookie}); resp.StatusCode != 200 || !strings.Contains(body, "cookie= ") {
		t.Fatalf("let in: %d %s", resp.StatusCode, body)
	}
	if resp, _ := send(t, front, sent{cookie: cookie, origin: "http://9999-cc-ffffffffffff.apps.example.com", method: "POST"}); resp.StatusCode != 403 {
		t.Errorf("another container's page: %d", resp.StatusCode)
	}
	// Its owner comes from the console and needs no password.
	_, owner := enter(t, front, g.cfg.Keys.Ticket(target, "ann"))
	if resp, _ := send(t, front, sent{cookie: owner}); resp.StatusCode != 200 {
		t.Errorf("the owner: %d", resp.StatusCode)
	}

	c, r := upgrade(t, front, cookie)
	g.Recheck(t.Context(), "")
	_, _ = io.WriteString(c, "still\n")
	if line, err := r.ReadString('\n'); err != nil || line != "still\n" {
		t.Fatalf("ended without reason: %q %v", line, err)
	}
	s.set(func() { s.hash = hashed(t, "open sesame") }) // set anew, if to the same
	g.Recheck(t.Context(), "")
	if _, err := r.ReadByte(); err != io.EOF {
		t.Errorf("a connection outlives the password: %v", err)
	}
	if resp, _ := send(t, front, sent{cookie: cookie}); resp.StatusCode != 403 {
		t.Errorf("the old password's cookie: %d", resp.StatusCode)
	}
	s.set(func() { s.hash = "" })
	for _, password := range []string{"open sesame", ""} {
		if resp, _, cookie := tell(t, front, password); resp.StatusCode != 403 || cookie != "" {
			t.Errorf("a private port takes password %q: %d", password, resp.StatusCode)
		}
	}
}

func TestGuessingIsSlowedDown(t *testing.T) {
	s, _, front := start(t)
	s.set(func() { s.public, s.hash = false, hashed(t, "open sesame") })
	status := func(password string) int { resp, _, _ := tell(t, front, password); return resp.StatusCode }
	for range guessesPerWindow - 1 {
		if got := status("wrong password"); got != 403 {
			t.Fatalf("a wrong password: %d", got)
		}
	}
	if got := status("open sesame"); got != http.StatusSeeOther {
		t.Fatalf("the password after wrong ones: %d", got)
	}
	for range guessesPerWindow { // counted from the start again
		if got := status("wrong password"); got != 403 {
			t.Fatalf("a wrong password: %d", got)
		}
	}
	if got := status("open sesame"); got != http.StatusTooManyRequests {
		t.Errorf("after too many: %d", got)
	}
}

func TestGuessesAreCountedByAddressAndForgotten(t *testing.T) {
	g, now := newGuesses(), time.Now()
	who := func(remote string) guesser { return guesser{target, network(remote)} }
	for range guessesPerWindow {
		if !g.count(who("[2001:db8::1]:1"), now) {
			t.Fatal("refused early")
		}
	}
	for remote, want := range map[string]bool{"[2001:db8::2]:9": false, "[2001:db8:0:1::1]:1": true, "192.0.2.1:1": true, "[::ffff:192.0.2.2]:1": true} {
		if got := g.count(who(remote), now); got != want {
			t.Errorf("%s: %v", remote, got)
		}
	}
	if !g.count(who("[2001:db8::1]:1"), now.Add(guessWindow)) || len(g.tried) != 1 {
		t.Errorf("a window later %d are remembered", len(g.tried))
	}
}
