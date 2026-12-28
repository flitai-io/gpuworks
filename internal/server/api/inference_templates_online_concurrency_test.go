package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/distribution"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
)

func TestOnlineCatalogCachedReadDoesNotBlockOnRefresh(t *testing.T) {
	raw, digest := templateUpdateFixture(t)
	source := newTestChannel(t)
	source.publishTemplateCatalog(raw, digest, inferencecatalog.PackageSchemaVersion)

	h := &apiHandlers{d: Deps{Outside: source.sources()}}
	router := chi.NewRouter()
	h.onlineTemplateRoutes(router)

	// Warm both the index cache and the parsed archive cache.
	warm := httptest.NewRecorder()
	router.ServeHTTP(warm, httptest.NewRequest(http.MethodGet, "/inference-templates/channels/nightly", nil))
	if warm.Code != http.StatusOK {
		t.Fatalf("warm GET = %d %s", warm.Code, warm.Body.String())
	}

	// Block the next index refresh (POST triggers refresh=true in Probe).
	source.mu.Lock()
	source.delays["nightly/index.json"] = 2 * time.Second
	source.mu.Unlock()

	postCtx, cancelPost := context.WithCancel(t.Context())
	defer cancelPost()
	postDone := make(chan struct{})
	go func() {
		defer close(postDone)
		body := `{"model_id":"org/portable","spec_name":"general","package_digest":"` + digest + `"}`
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(postCtx, http.MethodPost, "/inference-templates/channels/nightly", strings.NewReader(body)))
	}()

	// Wait until the POST request reaches the upstream index endpoint.
	deadline := time.Now().Add(time.Second)
	for countRequests(source, "nightly/index.json") < 2 {
		if time.Now().After(deadline) {
			t.Fatal("POST refresh did not reach upstream index")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Cached GET must return immediately without blocking behind the POST refresh.
	getDone := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inference-templates/channels/nightly", nil))
		getDone <- rec.Code
	}()
	select {
	case code := <-getDone:
		if code != http.StatusOK {
			t.Fatalf("cached GET during refresh = %d, want 200", code)
		}
	case <-time.After(250 * time.Millisecond):
		cancelPost()
		<-postDone
		t.Fatal("cached GET blocked behind in-flight POST refresh")
	}

	cancelPost()
	<-postDone
}

func TestOnlineCatalogLoadCoalescesAndRespectsWaiterCancellation(t *testing.T) {
	raw, digest := templateUpdateFixture(t)
	source := newTestChannel(t)
	source.publishTemplateCatalog(raw, digest, inferencecatalog.PackageSchemaVersion)

	started := make(chan struct{})
	release := make(chan struct{})
	var closeRelease sync.Once
	t.Cleanup(func() { closeRelease.Do(func() { close(release) }) })
	var once sync.Once
	var archiveCalls atomic.Int32

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/")
		if key == source.templatePath {
			archiveCalls.Add(1)
			once.Do(func() { close(started) })
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		source.serve(w, r)
	}))
	t.Cleanup(proxy.Close)

	client := &distribution.Client{
		Sources:      []string{proxy.URL},
		Keys:         distribution.Keys{"test": channelTestPublic},
		IndexTimeout: 5 * time.Second,
		StallTimeout: 5 * time.Second,
	}
	fetched, err := client.FetchIndex(t.Context(), "nightly")
	if err != nil {
		t.Fatal(err)
	}

	var cache onlineCatalogCache
	res1 := make(chan *onlineCatalogResult, 1)
	go func() { res1 <- cache.load(t.Context(), client, fetched) }()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("archive download did not start")
	}

	// A waiter that cancels must abort promptly without cancelling caller 1.
	waiterCtx, cancelWaiter := context.WithCancel(t.Context())
	waiterRes := make(chan *onlineCatalogResult, 1)
	go func() { waiterRes <- cache.load(waiterCtx, client, fetched) }()
	time.Sleep(20 * time.Millisecond)
	cancelWaiter()
	select {
	case got := <-waiterRes:
		if !errors.Is(got.downloadErr, context.Canceled) {
			t.Fatalf("cancelled waiter downloadErr = %v, want context.Canceled", got.downloadErr)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("cancelled waiter did not abort promptly")
	}

	// Second active caller joins the same in-flight download.
	res2 := make(chan *onlineCatalogResult, 1)
	go func() { res2 <- cache.load(t.Context(), client, fetched) }()
	time.Sleep(20 * time.Millisecond)

	closeRelease.Do(func() { close(release) })
	got1, got2 := <-res1, <-res2
	if got1.downloadErr != nil || got1.parseErr != nil || got1.list.Total != 1 {
		t.Fatalf("caller 1 failed: %+v", got1)
	}
	if got2 != got1 {
		t.Fatalf("caller 2 did not coalesce onto caller 1 result")
	}
	if got := archiveCalls.Load(); got != 1 {
		t.Fatalf("archive download count = %d, want 1", got)
	}
}
