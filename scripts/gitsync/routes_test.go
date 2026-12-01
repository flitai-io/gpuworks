package main

import (
	"context"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// The GitHub side is served by git's own smart-HTTP server (git
// http-backend), and the proxy is a real forward proxy that can be broken, so
// every route the syncer takes is git's real HTTP transport.

type httpSide struct {
	url       string
	backend   *httptest.Server
	proxy     *httptest.Server
	proxyHits atomic.Int64
	broken    atomic.Bool
}

func serveGitHubOverHTTP(t *testing.T, f *fixture) *httpSide {
	t.Helper()
	exec, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	backend := filepath.Join(strings.TrimSpace(string(exec)), "git-http-backend")
	f.run(f.github, "config", "http.receivepack", "true")
	side := &httpSide{}
	side.backend = httptest.NewServer(&cgi.Handler{
		Path: backend,
		Env:  []string{"GIT_PROJECT_ROOT=" + filepath.Dir(f.github), "GIT_HTTP_EXPORT_ALL=1"},
	})
	t.Cleanup(side.backend.Close)
	forward := &http.Transport{Proxy: nil}
	side.proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		side.proxyHits.Add(1)
		if side.broken.Load() {
			// What a dead upstream looks like to curl: the connection drops.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		out := r.Clone(r.Context())
		out.RequestURI = ""
		resp, err := forward.RoundTrip(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		buf := make([]byte, 32<<10)
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 {
				_, _ = w.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}))
	t.Cleanup(side.proxy.Close)
	side.url = side.backend.URL + "/" + filepath.Base(f.github)
	f.s.github = remote{Name: "github", URL: side.url, Routes: newRoutes(route{Name: "proxy", Proxy: side.proxy.URL}, route{Name: "direct"})}
	return side
}

func TestABrokenProxyFallsBackToDirectAndDirectIsTriedFirstAfterwards(t *testing.T) {
	f := newFixture(t)
	side := serveGitHubOverHTTP(t, f)
	side.broken.Store(true)
	// A proxy the service inherits does not leak into the direct route.
	t.Setenv("http_proxy", side.proxy.URL)
	t.Setenv("no_proxy", "")

	head := f.commit("on gitlab")
	f.run(f.work, "push", "--quiet", f.gitlab, "master")
	f.cycle()
	if got := f.ref(f.github, "refs/heads/master"); got != head {
		t.Fatalf("github master = %q, want %s", got, head)
	}
	if side.proxyHits.Load() == 0 {
		t.Fatal("the proxy, the first route, was never tried")
	}
	if first := f.s.github.Routes.order()[0].Name; first != "direct" {
		t.Fatalf("after the fallback %q is tried first, want direct", first)
	}

	hits := side.proxyHits.Load()
	head = f.commit("again on gitlab")
	f.run(f.work, "push", "--quiet", f.gitlab, "master")
	f.cycle()
	if got := f.ref(f.github, "refs/heads/master"); got != head {
		t.Fatalf("github master = %q, want %s", got, head)
	}
	if side.proxyHits.Load() != hits {
		t.Fatal("the broken proxy was tried again although direct works")
	}
}

func TestAWorkingProxyCarriesEveryCommand(t *testing.T) {
	f := newFixture(t)
	side := serveGitHubOverHTTP(t, f)
	t.Setenv("no_proxy", "127.0.0.1,localhost")

	head := f.commit("on github")
	f.run(f.work, "push", "--quiet", f.github, "master")
	f.cycle()
	if got := f.ref(f.gitlab, "refs/heads/master"); got != head {
		t.Fatalf("gitlab master = %q, want %s", got, head)
	}
	// ls-remote and fetch: each at least one request through the proxy, even
	// though no_proxy in the service's environment names the host.
	if side.proxyHits.Load() < 2 {
		t.Fatalf("proxy saw %d requests, want the listing and the fetch", side.proxyHits.Load())
	}
	if first := f.s.github.Routes.order()[0].Name; first != "proxy" {
		t.Fatalf("%q is tried first, want the proxy that works", first)
	}
}

func TestEveryRouteFailingFailsTheCycleNamingEach(t *testing.T) {
	f := newFixture(t)
	side := serveGitHubOverHTTP(t, f)
	side.broken.Store(true)
	side.backend.Close()

	_, err := f.s.cycle(context.Background())
	if err == nil {
		t.Fatal("the cycle succeeded with GitHub unreachable")
	}
	for _, want := range []string{"list github", "proxy failed", "direct failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), side.proxy.URL) {
		t.Fatalf("error names the proxy URL, which may carry credentials: %v", err)
	}
}
