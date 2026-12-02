package apprepo

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/appindex"
)

var known = []string{"nvidia"}

func compose(version string) string {
	return "name: hello\n" +
		"x-gpuworks:\n  schema: 2\n  version: \"" + version + "\"\n" +
		"  title: {en: Hello, zh: 你好}\n  description: {en: Hello, zh: 你好}\n" +
		"services:\n  web:\n    image: example/hello:" + version + "\n    x-gpuworks:\n      web: {health_path: /healthz}\n"
}

// repoFiles is a built index of hello 0.2.0 and 0.3.0.
func repoFiles(t *testing.T) appindex.MemFS {
	t.Helper()
	src := t.TempDir()
	write := func(v string) {
		if err := os.MkdirAll(filepath.Join(src, "hello"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, "hello", "compose.yaml"), []byte(compose(v)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("0.2.0")
	base, _, err := appindex.Build(src, appindex.BuildOptions{Known: known})
	if err != nil {
		t.Fatal(err)
	}
	write("0.3.0")
	files, _, err := appindex.Build(src, appindex.BuildOptions{Known: known, Base: base})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// server serves files below /repo/ as a static file server does; edit
// changes a response before it is written.
func server(t *testing.T, files appindex.MemFS, edit func(path string, w http.ResponseWriter) bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/repo/")
		if edit != nil && edit(p, w) {
			return
		}
		data, ok := files[p]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func codeOf(err error) string {
	var re *Error
	if errors.As(err, &re) {
		return re.Code
	}
	var ie *appindex.Error
	if errors.As(err, &ie) {
		return ie.Code
	}
	return ""
}

// A repository's index and every file it lists are fetched relative to
// the index's URL and verified; what a file server answers wrongly is
// refused with its code before anything is kept.
func TestFetchReadsAndVerifiesARepository(t *testing.T) {
	files := repoFiles(t)
	srv := server(t, files, nil)
	got, err := Fetch(context.Background(), srv.Client(), srv.URL+"/repo/index.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || string(got["hello/0.3.0/compose.yaml"]) != compose("0.3.0") {
		t.Fatalf("fetched %d files", len(got))
	}
	cases := map[string]struct {
		edit func(string, http.ResponseWriter) bool
		url  string
		code string
	}{
		"missing index": {url: srv.URL + "/nothing/index.json", code: CodeUnreachable},
		"server error": {edit: func(p string, w http.ResponseWriter) bool {
			w.WriteHeader(http.StatusBadGateway)
			return true
		}, code: CodeUnreachable},
		"tampered compose": {edit: func(p string, w http.ResponseWriter) bool {
			if p != "hello/0.2.0/compose.yaml" {
				return false
			}
			_, _ = w.Write([]byte(compose("0.2.0") + "# changed\n"))
			return true
		}, code: appindex.CodeChecksum},
		"missing compose": {edit: func(p string, w http.ResponseWriter) bool {
			if p != "hello/0.3.0/compose.yaml" {
				return false
			}
			w.WriteHeader(http.StatusNotFound)
			return true
		}, code: CodeUnreachable},
		"oversized compose": {edit: func(p string, w http.ResponseWriter) bool {
			if p != "hello/0.3.0/compose.yaml" {
				return false
			}
			_, _ = w.Write(make([]byte, appindex.MaxComposeBytes+1))
			return true
		}, code: appindex.CodeLimit},
		"not an index": {edit: func(p string, w http.ResponseWriter) bool {
			if p != "index.json" {
				return false
			}
			_, _ = w.Write([]byte(`<html>`))
			return true
		}, code: appindex.CodeInvalid},
		"other scheme": {url: "file:///etc/passwd", code: CodeUnreachable},
	}
	for name, c := range cases {
		target := c.url
		if target == "" {
			target = server(t, files, c.edit).URL + "/repo/index.json"
		}
		fetched, err := Fetch(context.Background(), srv.Client(), target)
		if err == nil {
			// Fetch reads; Put verifies.
			_, err = (&Cache{root: t.TempDir(), known: known, loaded: map[string]*Loaded{}}).Put(fetched)
		}
		if got := codeOf(err); got != c.code {
			t.Errorf("%s: %s (%v), want %s", name, got, err, c.code)
		}
	}
}

// A repository that does not answer in time is unreachable within the
// caller's deadline, and the client's proxy carries the requests, as it
// does the image and template catalogs'.
func TestFetchHonoursDeadlinesAndTheProxy(t *testing.T) {
	files := repoFiles(t)
	slow := server(t, files, func(string, http.ResponseWriter) bool {
		time.Sleep(2 * time.Second)
		return false
	})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Fetch(ctx, slow.Client(), slow.URL+"/repo/index.json"); codeOf(err) != CodeUnreachable || time.Since(start) > time.Second {
		t.Fatalf("slow repository: %v after %v", err, time.Since(start))
	}
	origin := server(t, files, nil)
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		resp, err := http.Get(r.URL.String())
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		buf := make([]byte, 32<<10)
		for {
			n, err := resp.Body.Read(buf)
			_, _ = w.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
	if _, err := Fetch(context.Background(), client, origin.URL+"/repo/index.json"); err != nil {
		t.Fatal(err)
	}
	if proxied.Load() != 3 {
		t.Fatalf("%d requests went through the proxy, want 3", proxied.Load())
	}
}

// The cache stores a verified index by the digest of its bundle, reads it
// back after a restart, and answers a digest it holds no bundle for as not
// cached.
func TestCacheStoresVerifiedIndexes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app-indexes")
	c, err := NewCache(root, known)
	if err != nil {
		t.Fatal(err)
	}
	l, err := c.Put(repoFiles(t))
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.Put(repoFiles(t))
	if err != nil || again.Digest != l.Digest {
		t.Fatalf("same files, other digest: %v %v", again, err)
	}
	restarted, _ := NewCache(root, known)
	got, err := restarted.Load("lab", l.Digest)
	if err != nil || len(got.Index.Apps[0].Versions) != 2 {
		t.Fatalf("load after restart: %+v %v", got, err)
	}
	if _, err := restarted.Load("lab", strings.Repeat("0", 64)); codeOf(err) != CodeNotCached {
		t.Fatalf("unknown digest: %v", err)
	}
	if _, err := restarted.Load("lab", "../../etc/passwd"); codeOf(err) != CodeNotCached {
		t.Fatalf("bad digest: %v", err)
	}
	restarted.Remove(l.Digest)
	if _, err := restarted.Load("lab", l.Digest); codeOf(err) != CodeNotCached {
		t.Fatalf("removed: %v", err)
	}
	bad := repoFiles(t)
	bad["hello/0.2.0/compose.yaml"] = []byte("tampered")
	if _, err := c.Put(bad); codeOf(err) != appindex.CodeChecksum {
		t.Fatalf("tampered put: %v", err)
	}
	if _, err := NewCache("/", known); err == nil {
		t.Fatal("a cache at /")
	}
}
