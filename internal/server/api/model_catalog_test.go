package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestCatalogOnlyReadsListingsRevisionAndReadme(t *testing.T) {
	for _, tc := range []struct {
		s, p string
		ok   bool
	}{
		{"huggingface", "/api/models", true},
		{"modelscope", "/api/v1/models/Qwen/Qwen3-8B/commits", true},
		{"modelscope", "/models/Qwen/Qwen3-8B/resolve/master/README.md", true},
		{"huggingface", "/openai-community/gpt2/resolve/main/README.md", true},
		{"huggingface", "//example.com/api/models", false},
		{"huggingface", "/org/repo/resolve/main/weights.bin", false},
		{"modelscope", "/models/../repo/resolve/master/README.md", false},
		{"url", "/api/models", false},
	} {
		if catalogResource(tc.s, tc.p) != tc.ok {
			t.Errorf("catalogResource(%q,%q) want %t", tc.s, tc.p, tc.ok)
		}
	}
}

func TestCatalogIsAnAuthenticatedReadOnlyRoute(t *testing.T) {
	rig := newPullRig(t)
	for _, tc := range []struct {
		token, method, path string
		status              int
	}{
		{"", "GET", "/api/v1/models/catalog", http.StatusUnauthorized},
		{rig.member, "GET", "/api/v1/models/catalog?source=huggingface&path=/weights.bin", http.StatusBadRequest},
		{rig.member, "POST", "/api/v1/models/catalog", http.StatusMethodNotAllowed},
	} {
		if status, body := rig.do(tc.token, tc.method, tc.path, ""); status != tc.status {
			t.Errorf("%s %s = %d %s, want %d", tc.method, tc.path, status, body, tc.status)
		}
	}
}

func TestCatalogUsesOnlyConfiguredSitesAndPreservesRateLimits(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/models" || r.URL.Query().Get("limit") != "10" {
			t.Errorf("upstream request = %s", r.URL)
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("forwarded management credentials")
		}
		if r.URL.Query().Get("search") == "qwen" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Link", "</api/models?cursor=next>; rel=next")
		_, _ = w.Write([]byte(`[{"id":"org/repo"}]`))
	}))
	defer site.Close()
	st := metadataSourcesStore(t, "catalog_sites")
	_, err := st.CreatePullSourceRule(store.PullSourceRuleSpec{Match: "https://huggingface.co", Endpoints: []string{site.URL}, ControlPlane: true})
	if err != nil {
		t.Fatal(err)
	}
	h := apiHandlers{d: Deps{Store: st, Outside: OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}}}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/models/catalog?source=huggingface&path=/api/models&search=qwen&limit=9999", nil)
	req.Header.Set("Cookie", "session=private")
	h.modelCatalog(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limit = %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.modelCatalog(rec, httptest.NewRequest("GET", "/api/v1/models/catalog?source=huggingface&path=/api/models", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `[{"id":"org/repo"}]` || rec.Header().Get("X-Catalog-Link") != "</api/models?cursor=next>; rel=next" {
		t.Fatalf("catalog response = %d %q, link = %q", rec.Code, rec.Body.String(), rec.Header().Get("X-Catalog-Link"))
	}
}

func TestModelCatalogFailsOverFromHungAndStalledCandidatesWithWarnLog(t *testing.T) {
	prevTotal, prevHeader, prevIdle := modelCatalogTotalTimeout, modelCatalogAttemptHeaderTimeout, modelCatalogAttemptIdleTimeout
	modelCatalogTotalTimeout = 2 * time.Second
	modelCatalogAttemptHeaderTimeout = 150 * time.Millisecond
	modelCatalogAttemptIdleTimeout = 150 * time.Millisecond
	t.Cleanup(func() {
		modelCatalogTotalTimeout, modelCatalogAttemptHeaderTimeout, modelCatalogAttemptIdleTimeout = prevTotal, prevHeader, prevIdle
	})

	var fallbackHits atomic.Int32
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackHits.Add(1)
		_, _ = w.Write([]byte(`[{"id":"org/fallback"}]`))
	}))
	t.Cleanup(healthy.Close)

	t.Run("hung header candidate fails over to healthy candidate", func(t *testing.T) {
		hung := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		t.Cleanup(hung.Close)

		st := metadataSourcesStore(t, "catalog_hung_failover")
		_, err := st.CreatePullSourceRule(store.PullSourceRuleSpec{
			Match:        "https://huggingface.co",
			Endpoints:    []string{hung.URL, healthy.URL},
			ControlPlane: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		var logBuf bytes.Buffer
		h := apiHandlers{d: Deps{
			Store:   st,
			Log:     slog.New(slog.NewJSONHandler(&logBuf, nil)),
			Outside: OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}},
		}}
		started := time.Now()
		rec := httptest.NewRecorder()
		h.modelCatalog(rec, httptest.NewRequest(http.MethodGet, "/api/v1/models/catalog?source=huggingface&path=/api/models", nil))
		elapsed := time.Since(started)
		if rec.Code != http.StatusOK || rec.Body.String() != `[{"id":"org/fallback"}]` {
			t.Fatalf("failover response = %d %q (elapsed=%v), want 200 fallback", rec.Code, rec.Body.String(), elapsed)
		}
		if elapsed > time.Second {
			t.Fatalf("failover took %v, expected prompt header timeout (~150ms)", elapsed)
		}
		logged := logBuf.String()
		if !strings.Contains(logged, `"level":"WARN"`) || !strings.Contains(logged, `"timed_out":true`) || !strings.Contains(logged, "context deadline exceeded") {
			t.Fatalf("expected structured WARN log preserving DeadlineExceeded, got: %s", logged)
		}
	})

	t.Run("mid-body stalled candidate fails over to healthy candidate", func(t *testing.T) {
		stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1024")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[{"id":"partial`))
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}))
		t.Cleanup(stalled.Close)

		st := metadataSourcesStore(t, "catalog_stall_failover")
		_, err := st.CreatePullSourceRule(store.PullSourceRuleSpec{
			Match:        "https://huggingface.co",
			Endpoints:    []string{stalled.URL, healthy.URL},
			ControlPlane: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		var logBuf bytes.Buffer
		h := apiHandlers{d: Deps{
			Store:   st,
			Log:     slog.New(slog.NewJSONHandler(&logBuf, nil)),
			Outside: OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}},
		}}
		started := time.Now()
		rec := httptest.NewRecorder()
		h.modelCatalog(rec, httptest.NewRequest(http.MethodGet, "/api/v1/models/catalog?source=huggingface&path=/api/models", nil))
		elapsed := time.Since(started)
		if rec.Code != http.StatusOK || rec.Body.String() != `[{"id":"org/fallback"}]` {
			t.Fatalf("stall failover response = %d %q (elapsed=%v), want 200 fallback", rec.Code, rec.Body.String(), elapsed)
		}
		if elapsed > time.Second {
			t.Fatalf("stall failover took %v, expected prompt idle timeout (~150ms)", elapsed)
		}
		logged := logBuf.String()
		if !strings.Contains(logged, `"level":"WARN"`) || !strings.Contains(logged, `"timed_out":true`) || !strings.Contains(logged, `"bytes_read":15`) {
			t.Fatalf("expected structured WARN log with bytes_read=15 and timed_out=true, got: %s", logged)
		}
	})

	t.Run("slow steady stream exceeding single-attempt idle timeout succeeds within outer budget", func(t *testing.T) {
		chunks := []string{`[{"id":"org/a"},`, `{"id":"org/b"},`, `{"id":"org/c"},`, `{"id":"org/d"}]`}
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			for i, c := range chunks {
				_, _ = w.Write([]byte(c))
				_ = http.NewResponseController(w).Flush()
				if i < len(chunks)-1 {
					select {
					case <-time.After(70 * time.Millisecond):
					case <-r.Context().Done():
						return
					}
				}
			}
		}))
		t.Cleanup(slow.Close)

		st := metadataSourcesStore(t, "catalog_slow_stream")
		_, err := st.CreatePullSourceRule(store.PullSourceRuleSpec{
			Match:        "https://huggingface.co",
			Endpoints:    []string{slow.URL},
			ControlPlane: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		h := apiHandlers{d: Deps{
			Store:   st,
			Outside: OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}},
		}}
		rec := httptest.NewRecorder()
		h.modelCatalog(rec, httptest.NewRequest(http.MethodGet, "/api/v1/models/catalog?source=huggingface&path=/api/models", nil))
		want := strings.Join(chunks, "")
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Fatalf("slow stream response = %d %q, want 200 %q", rec.Code, rec.Body.String(), want)
		}
	})
}
