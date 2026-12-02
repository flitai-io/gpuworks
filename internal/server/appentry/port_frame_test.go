package appentry

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// frameAllowed is how a browser applies the frame-ancestors directives of
// a response's policies to a document at origin self whose ancestors are
// listed nearest first (CSP Level 3, "frame-ancestors"): every policy must
// allow every ancestor. Only the sources the entry writes are understood:
// 'none', 'self' and a scheme-host-port origin.
func frameAllowed(policies []string, self string, ancestors []string) bool {
	for _, policy := range policies {
		for _, d := range strings.Split(policy, ";") {
			fields := strings.Fields(d)
			if len(fields) == 0 || !strings.EqualFold(fields[0], "frame-ancestors") {
				continue
			}
			for _, ancestor := range ancestors {
				ok := false
				for _, source := range fields[1:] {
					switch {
					case source == "'none'":
					case source == "'self'":
						ok = ok || ancestor == self
					default:
						ok = ok || ancestor == source
					}
				}
				if !ok {
					return false
				}
			}
		}
	}
	return true
}

// In entry mode port the console frames the app's page, and the app frames
// its own pages inside it: EvalScope's classic interface shows its charts
// and reports in iframes on the entry origin. Such a sub-document has the
// app's page and the console above it, and the browser checks both against
// the entry's frame-ancestors. The app's page in the console may be framed;
// so may its own sub-document; any other origin may frame neither.
func TestTheAppMayFrameItsOwnPagesOnTheEntryPort(t *testing.T) {
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The app's own policy would deny it; the entry's replaces it.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<iframe src="/report/1.html"></iframe>`))
	}))
	c := h.login()
	entry := fmt.Sprintf("http://127.0.0.1:%d", h.port)
	for _, path := range []string{"/", "/report/1.html"} {
		resp := h.get(path, c)
		_ = body(t, resp)
		policies := resp.Header.Values("Content-Security-Policy")
		if !frameAllowed(policies, entry, []string{testConsole}) {
			t.Fatalf("%s: the console may not frame the app's page: %q", path, policies)
		}
		if !frameAllowed(policies, entry, []string{entry, testConsole}) {
			t.Fatalf("%s: the app's page may not frame its own sub-document: %q", path, policies)
		}
		for _, ancestors := range [][]string{
			{"http://evil.example"},
			{entry, "http://evil.example"},
			{"http://evil.example", testConsole},
		} {
			if frameAllowed(policies, entry, ancestors) {
				t.Fatalf("%s: framed under %v: %q", path, ancestors, policies)
			}
		}
	}
	// The policy the entry wrote before: the console alone. A sub-document
	// of the app under it is refused, which is what broke the classic UI.
	if frameAllowed([]string{"frame-ancestors " + testConsole}, entry, []string{entry, testConsole}) {
		t.Fatal("the evaluator does not check every ancestor")
	}
}
