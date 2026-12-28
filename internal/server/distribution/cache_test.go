package distribution

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func indexRequests(s *objectStore, channel string) int {
	n := 0
	for _, r := range s.requestLog() {
		if strings.HasPrefix(r, channel+"/index.json") {
			n++
		}
	}
	return n
}

// Concurrent probes share one request, and a fresh probe is reused until a
// manual check asks again.
func TestCheckCacheProbeReusesAFreshCheck(t *testing.T) {
	store := newObjectStore(t)
	publish(t, testIndex("nightly"), store)
	store.fail("nightly/index.json", fault{delay: 100 * time.Millisecond})
	client := clientFor(store)
	var cache CheckCache
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if fetched, err, _ := cache.Probe(context.Background(), client, "nightly", false, nil); err != nil || fetched.Index.Server.ReleaseID != "abc1234" {
				t.Errorf("probe = %+v, %v", fetched, err)
			}
		}()
	}
	wg.Wait()
	if got := indexRequests(store, "nightly"); got != 1 {
		t.Fatalf("five probes asked %d times, want once", got)
	}
	if _, _, at := cache.Probe(context.Background(), client, "nightly", true, nil); at.IsZero() || indexRequests(store, "nightly") != 2 {
		t.Fatalf("a refresh did not ask again: %d requests", indexRequests(store, "nightly"))
	}
	// Another channel is another check.
	cache.Probe(context.Background(), client, "release", false, nil)
	if got := indexRequests(store, "release"); got != 1 {
		t.Fatalf("release asked %d times", got)
	}
}

// A caller that goes away does not record the sources as failed.
func TestCheckCacheIgnoresACancelledProbe(t *testing.T) {
	store := newObjectStore(t)
	publish(t, testIndex("nightly"), store)
	store.fail("nightly/index.json", fault{delay: time.Second, once: true})
	client := clientFor(store)
	var cache CheckCache
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err, _ := cache.Probe(ctx, client, "nightly", false, nil); err == nil {
		t.Fatal("a cancelled probe succeeded")
	}
	if fetched, err, _ := cache.Probe(context.Background(), client, "nightly", false, nil); err != nil || fetched == nil {
		t.Fatalf("the probe after a cancelled one = %+v, %v", fetched, err)
	}
}

// Prefetch returns at once, runs one probe at a time, clears its mark when
// done, and asks a failed channel again only after FailedCheckTTL.
func TestCheckCachePrefetch(t *testing.T) {
	store := newObjectStore(t)
	publish(t, testIndex("nightly"), store)
	store.fail("nightly/index.json", fault{delay: 200 * time.Millisecond})
	client := clientFor(store)
	var cache CheckCache
	waitIdle := func() {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for cache.prefetching.Load() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if cache.prefetching.Load() {
			t.Fatal("the prefetch never finished")
		}
	}
	start := time.Now()
	for i := 0; i < 5; i++ {
		cache.Prefetch(client, "nightly", time.Minute, nil)
	}
	if waited := time.Since(start); waited > 150*time.Millisecond {
		t.Fatalf("prefetch waited %s for the sources", waited)
	}
	if !cache.prefetching.Load() {
		t.Fatal("no prefetch is running")
	}
	waitIdle()
	if got := indexRequests(store, "nightly"); got != 1 {
		t.Fatalf("five prefetches asked the sources %d times, want once", got)
	}
	// Fresh: nothing to do.
	cache.Prefetch(client, "nightly", time.Minute, nil)
	waitIdle()
	if got := indexRequests(store, "nightly"); got != 1 {
		t.Fatalf("a fresh check was asked again: %d requests", got)
	}

	cache.mu.Lock()
	cache.err, cache.at = errors.New("every source failed"), time.Now().UTC().Add(-FailedCheckTTL+time.Minute)
	cache.mu.Unlock()
	cache.Prefetch(client, "nightly", time.Minute, nil)
	waitIdle()
	if got := indexRequests(store, "nightly"); got != 1 {
		t.Fatalf("a failure inside its retry window was asked again: %d requests", got)
	}
	cache.mu.Lock()
	cache.at = time.Now().UTC().Add(-FailedCheckTTL - time.Second)
	cache.mu.Unlock()
	cache.Prefetch(client, "nightly", time.Minute, nil)
	waitIdle()
	if got := indexRequests(store, "nightly"); got != 2 {
		t.Fatalf("a failure past its retry window was not asked again: %d requests", got)
	}
}

func TestCheckCacheTryCachedRetainsProbeIdentityAndFailure(t *testing.T) {
	store := newObjectStore(t)
	publish(t, testIndex("nightly"), store)
	client := clientFor(store)
	var cache CheckCache
	if f, err, at, ok := cache.TryCached("nightly"); ok || f != nil || err != nil || !at.IsZero() {
		t.Fatalf("empty cache = %+v, %v, %v, %v", f, err, at, ok)
	}
	fetched, err, checkedAt := cache.Probe(context.Background(), client, "nightly", false, nil)
	if err != nil || fetched == nil || fetched.KeyID != testKeyID {
		t.Fatalf("verified probe = %+v, %v", fetched, err)
	}
	if f, err, at, ok := cache.TryCached("nightly"); !ok || f != fetched || err != nil || !at.Equal(checkedAt) {
		t.Fatalf("cached probe = %+v, %v, %v, %v", f, err, at, ok)
	}
	if f, err, at, ok := cache.TryCached("release"); ok || f != nil || err != nil || !at.IsZero() {
		t.Fatalf("another channel borrowed cached nightly: %+v, %v, %v, %v", f, err, at, ok)
	}
	store.put("nightly/index.json", []byte(`{"schema":1,"channel":"nightly"}`))
	if _, err, _ := cache.Probe(context.Background(), client, "nightly", true, nil); err == nil {
		t.Fatal("unsigned index was accepted")
	}
	if f, err, at, ok := cache.TryCached("nightly"); !ok || f != nil || err == nil || at.IsZero() {
		t.Fatalf("failed probe resurrected earlier publication: %+v, %v, %v, %v", f, err, at, ok)
	}
}

func TestCheckCacheReadsDoNotBlockDuringInflightProbe(t *testing.T) {
	store := newObjectStore(t)
	publish(t, testIndex("nightly"), store)
	publish(t, testIndex("release"), store)
	started, release := make(chan struct{}), make(chan struct{})
	var startOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	// Wrap the object store with a controlled blocking handler for nightly.
	store.fail("nightly/index.json", fault{delay: 0})
	client := clientFor(store)
	baseTransport := client.httpClient().Transport
	client.HTTP = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/nightly/index.json") {
			startOnce.Do(func() { close(started) })
			select {
			case <-release:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return baseTransport.RoundTrip(req)
	})}

	var cache CheckCache
	firstDone := make(chan error, 1)
	go func() {
		fetched, err, _ := cache.Probe(context.Background(), client, "nightly", false, nil)
		if err == nil && fetched == nil {
			err = errors.New("nil fetched")
		}
		firstDone <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("nightly probe never reached transport")
	}

	// Non-blocking snapshot/cached reads must return immediately while nightly is in flight.
	readStart := time.Now()
	if f, err, at, ok := cache.Cached("nightly"); ok || f != nil || err != nil || !at.IsZero() {
		t.Fatalf("Cached during first probe = %+v, %v, %v, %v", f, err, at, ok)
	}
	if _, _, _, ok, fresh, checking := cache.Snapshot("nightly"); ok || fresh || !checking {
		t.Fatalf("Snapshot during first probe: ok=%v fresh=%v checking=%v", ok, fresh, checking)
	}
	if waited := time.Since(readStart); waited > 200*time.Millisecond {
		t.Fatalf("cached reads blocked for %s during in-flight probe", waited)
	}

	// A second waiter with a short timeout returns on its own deadline without cancelling the first waiter.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer shortCancel()
	if _, err, _ := cache.Probe(shortCtx, client, "nightly", false, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("short waiter err = %v, want DeadlineExceeded", err)
	}

	// Another channel is not blocked by nightly's in-flight probe.
	relStart := time.Now()
	if fetched, err, _ := cache.Probe(context.Background(), client, "release", false, nil); err != nil || fetched == nil {
		t.Fatalf("release probe while nightly blocked = %+v, %v", fetched, err)
	}
	if waited := time.Since(relStart); waited > time.Second {
		t.Fatalf("release probe waited %s behind nightly", waited)
	}

	unblock()
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatalf("first nightly probe failed after second waiter timed out: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first nightly probe did not finish")
	}

	// Seed cache with nightly and verify a refresh in flight still serves the previous snapshot immediately.
	if _, err, _ := cache.Probe(context.Background(), client, "nightly", true, nil); err != nil {
		t.Fatalf("warm nightly probe: %v", err)
	}
	started2, release2 := make(chan struct{}), make(chan struct{})
	var start2Once, release2Once sync.Once
	unblock2 := func() { release2Once.Do(func() { close(release2) }) }
	t.Cleanup(unblock2)
	client.HTTP = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/nightly/index.json") {
			start2Once.Do(func() { close(started2) })
			select {
			case <-release2:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return baseTransport.RoundTrip(req)
	})}
	refreshDone := make(chan error, 1)
	go func() {
		_, err, _ := cache.Probe(context.Background(), client, "nightly", true, nil)
		refreshDone <- err
	}()
	select {
	case <-started2:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh probe never started")
	}
	if f, err, at, ok, fresh, checking := cache.Snapshot("nightly"); !ok || f == nil || err != nil || at.IsZero() || !fresh || !checking {
		t.Fatalf("Snapshot during refresh lost previous cache: ok=%v f=%v err=%v at=%v fresh=%v checking=%v", ok, f != nil, err, at, fresh, checking)
	}
	unblock2()
	if err := <-refreshDone; err != nil {
		t.Fatalf("refresh probe failed: %v", err)
	}
}

func TestCheckCacheRefreshRaceAndCancelCleanup(t *testing.T) {
	store := newObjectStore(t)
	oldIdx := testIndex("nightly")
	oldIdx.Server.ReleaseID = "rel-old"
	publish(t, oldIdx, store)

	oldStarted, releaseOld := make(chan struct{}), make(chan struct{})
	var reqCount int
	var mu sync.Mutex
	client := clientFor(store)
	baseTransport := client.httpClient().Transport
	client.HTTP = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		reqCount++
		n := reqCount
		mu.Unlock()
		if n == 1 {
			close(oldStarted)
			select {
			case <-releaseOld:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return baseTransport.RoundTrip(req)
	})}

	var cache CheckCache
	oldDone := make(chan error, 1)
	go func() {
		_, err, _ := cache.Probe(context.Background(), client, "nightly", false, nil)
		oldDone <- err
	}()
	select {
	case <-oldStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first probe never started")
	}

	// Publish a newer index and issue a forced refresh while the older probe is still blocked.
	newIdx := testIndex("nightly")
	newIdx.Server.ReleaseID = "rel-new"
	publish(t, newIdx, store)
	refreshed, err, _ := cache.Probe(context.Background(), client, "nightly", true, nil)
	if err != nil || refreshed == nil || refreshed.Index.Server.ReleaseID != "rel-new" {
		t.Fatalf("refresh probe = %+v, %v", refreshed, err)
	}

	// Now let the slower, older probe finish: it must NOT overwrite rel-new in the cache.
	close(releaseOld)
	if err := <-oldDone; err != nil {
		t.Fatalf("older probe failed: %v", err)
	}
	cached, cachedErr, _, ok := cache.Cached("nightly")
	if !ok || cachedErr != nil || cached == nil || cached.Index.Server.ReleaseID != "rel-new" {
		t.Fatalf("older probe overwrote newer refresh: ok=%v err=%v cached=%+v", ok, cachedErr, cached)
	}

	// Cancelling the sole waiter must clean inflight immediately.
	blockStarted, releaseBlock := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(releaseBlock) })
	client.HTTP = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		select {
		case blockStarted <- struct{}{}:
		default:
		}
		select {
		case <-releaseBlock:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
		return baseTransport.RoundTrip(req)
	})}
	ctx, cancel := context.WithCancel(context.Background())
	cancelDone := make(chan error, 1)
	go func() {
		_, err, _ := cache.Probe(ctx, client, "release", false, nil)
		cancelDone <- err
	}()
	select {
	case <-blockStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("blocked release probe never started")
	}
	if _, _, _, _, _, checking := cache.Snapshot("release"); !checking {
		t.Fatal("expected Snapshot to report checking=true while probe is in flight")
	}
	cancel()
	if err := <-cancelDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled probe err = %v, want context.Canceled", err)
	}
	if _, _, _, _, _, checking := cache.Snapshot("release"); checking {
		t.Fatal("expected Snapshot to report checking=false after sole waiter cancelled")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
