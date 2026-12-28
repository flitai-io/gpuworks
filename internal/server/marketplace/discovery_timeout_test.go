package marketplace

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/outbound"
)

type logRecord struct {
	Level   slog.Level
	Message string
	Attrs   map[string]any
}

type captureLogHandler struct {
	mu      sync.Mutex
	records []logRecord
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]any)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, logRecord{Level: r.Level, Message: r.Message, Attrs: attrs})
	h.mu.Unlock()
	return nil
}

func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureLogHandler) snapshot() []logRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]logRecord, len(h.records))
	copy(out, h.records)
	return out
}

func (h *captureLogHandler) clear() {
	h.mu.Lock()
	h.records = nil
	h.mu.Unlock()
}

// buildLargeSignedIndex creates a valid, signed catalog/index.json exceeding
// 1.6 MiB to mirror the production FlitAI catalog size.
func buildLargeSignedIndex(t *testing.T, a authority, revision int64, minBytes int) ([]byte, int) {
	t.Helper()
	var env envelope
	check(t, json.Unmarshal(fixture(t, "index.json"), &env))
	raw, err := decode64(env.Payload)
	check(t, err)
	var base planIndex
	check(t, strictJSON(raw, &base))
	if len(base.Plans) == 0 {
		t.Fatal("empty fixture index")
	}
	templatePlan := base.Plans[0]
	templatePlan.Source = "community"
	templatePlan.GPUs = chipmatch.Predicate{Vendor: "nvidia", Name: "H20"}
	templatePlan.TitleEN = strings.Repeat("Large catalog entry ", 240)
	templatePlan.TitleZH = strings.Repeat("大规模模板市场测试条目", 160)

	plans := make([]Plan, 0, 180)
	for i := 1; i <= 180; i++ {
		p := templatePlan
		p.PlanID = fmt.Sprintf("plan-%05d", i)
		p.ReleaseID = fmt.Sprintf("rel-%05d-r%d", i, revision)
		p.ModelKey = fmt.Sprintf("acme/model-%05d", i)
		p.SpecName = fmt.Sprintf("spec-%05d", i)
		plans = append(plans, p)
	}
	idx := planIndex{
		head:  head{HubID: flitai, Revision: revision, ExpiresAt: testNow.Add(time.Hour)},
		Plans: plans,
	}
	signed := signForTest(t, indexPurpose, "index-lab", a.index, idx)
	if len(signed) < minBytes {
		t.Fatalf("signed index too small: %d < %d", len(signed), minBytes)
	}
	return signed, len(plans)
}

func authorityTrustDoc(t *testing.T, a authority) []byte {
	t.Helper()
	trust := repositoryTrust{
		Hub: flitai,
		Root: publicRoot{
			ID:     "root",
			Public: b64.EncodeToString(a.hub.Roots["root"]),
		},
	}
	for id, pub := range a.hub.Official {
		trust.Official = publicRoot{ID: id, Public: b64.EncodeToString(pub)}
		break
	}
	raw, err := json.Marshal(trust)
	check(t, err)
	return raw
}

func withCatalogTimeouts(t *testing.T, client, discovery, refresh, release time.Duration) {
	t.Helper()
	prevClient, prevDiscovery, prevRefresh, prevRelease := catalogClientTimeout, discoveryTimeout, catalogRefreshTimeout, releaseReadTimeout
	catalogClientTimeout, discoveryTimeout, catalogRefreshTimeout, releaseReadTimeout = client, discovery, refresh, release
	t.Cleanup(func() {
		catalogClientTimeout, discoveryTimeout, catalogRefreshTimeout, releaseReadTimeout = prevClient, prevDiscovery, prevRefresh, prevRelease
	})
}

func assertTimeoutProductError(t *testing.T, err error) {
	t.Helper()
	var pe *messages.ProductError
	if !errors.As(err, &pe) {
		t.Fatalf("expected *messages.ProductError, got %T (%v)", err, err)
	}
	if pe.Code() != messages.ErrorCommunityUnavailable {
		t.Fatalf("code = %q, want %q", pe.Code(), messages.ErrorCommunityUnavailable)
	}
	if got := pe.Params()["reason"]; got != "timeout" {
		t.Fatalf("params.reason = %v, want %q (params=%+v)", got, "timeout", pe.Params())
	}
	if !strings.Contains(strings.ToLower(pe.Error()), "timed out") {
		t.Fatalf("error message %q does not indicate timeout", pe.Error())
	}
}

type slowMarketFixture struct {
	repo        *Repository
	logs        *captureLogHandler
	server      *httptest.Server
	mode        atomic.Value
	indexStage  atomic.Int32
	discoveries atomic.Int32
	indexReads  atomic.Int32
	planCount   int
}

func newSlowMarketFixture(t *testing.T, chunkDelay time.Duration, chunks int) *slowMarketFixture {
	t.Helper()
	a := newAuthority(t)
	trustDoc := authorityTrustDoc(t, a)
	keysDoc := a.certificate(t, a.keys)
	revDoc := a.revocations(t, 1, []Revocation{})
	indexV1, planCount := buildLargeSignedIndex(t, a, 1, 1600*1024)
	indexV2, _ := buildLargeSignedIndex(t, a, 2, 1600*1024)

	fx := &slowMarketFixture{
		logs:      &captureLogHandler{},
		planCount: planCount,
	}
	fx.mode.Store("slow")

	fx.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode := fx.mode.Load().(string)
		switch r.URL.Path {
		case "/api/v1/catalog/trust.json":
			fx.discoveries.Add(1)
			if mode == "silent-trust" {
				<-r.Context().Done()
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(trustDoc)
		case "/api/v1/catalog/keys.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(keysDoc)
		case "/api/v1/catalog/revocations.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(revDoc)
		case "/api/v1/catalog/index.json":
			fx.indexReads.Add(1)
			if mode == "silent-index" {
				<-r.Context().Done()
				return
			}
			doc := indexV1
			if fx.indexStage.Load() == 2 {
				doc = indexV2
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(doc)))
			step := max(len(doc)/chunks, 1)
			for off, i := 0, 0; off < len(doc); off, i = off+step, i+1 {
				end := min(off+step, len(doc))
				if _, err := w.Write(doc[off:end]); err != nil {
					return
				}
				_ = http.NewResponseController(w).Flush()
				if mode == "stall-index" && i == 1 {
					<-r.Context().Done()
					return
				}
				if mode == "trickle-index" {
					for {
						select {
						case <-r.Context().Done():
							return
						case <-time.After(chunkDelay):
						}
						if end >= len(doc) {
							return
						}
						next := min(end+16, len(doc))
						if _, err := w.Write(doc[end:next]); err != nil {
							return
						}
						_ = http.NewResponseController(w).Flush()
						end = next
					}
				}
				if end < len(doc) && chunkDelay > 0 {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(chunkDelay):
					}
				}
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(fx.server.Close)

	tr := outbound.TransportWithRoute(func() (outbound.Route, error) {
		return outbound.Route{Direct: true}, nil
	}, func() []string { return []string{"127.0.0.1"} })
	pool := x509.NewCertPool()
	pool.AddCert(fx.server.Certificate())
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	t.Cleanup(tr.CloseIdleConnections)

	db := testDB(t, ":memory:")
	opts := OfflineConfig{
		Directory: t.TempDir(),
		Now:       func() time.Time { return testNow },
		Log:       slog.New(fx.logs),
	}
	repo, err := OpenRepository(t.Context(), db, nil, opts, tr)
	check(t, err)
	cfg := repo.current.Load().config
	cfg.PublicEndpoint = fx.server.URL + "/marketplace"
	cfg.Endpoint = cfg.PublicEndpoint
	view, err := repo.build(cfg, nil)
	check(t, err)
	if !view.pending {
		t.Fatal("expected fresh FlitAI install to start pending discovery")
	}
	repo.current.Store(view)
	fx.repo = repo
	return fx
}

// Guards the production defaults so a future change cannot regress discovery or
// refresh back to a 15s cap smaller than catalogClientTimeout and too tight for
// a >1.6 MiB signed index over slow links.
func TestDiscoveryDefaultTimeoutsLeaveHeadroomForLargeIndex(t *testing.T) {
	if catalogClientTimeout < 30*time.Second {
		t.Fatalf("catalogClientTimeout = %v, want >= 30s", catalogClientTimeout)
	}
	if discoveryTimeout < 2*time.Minute {
		t.Fatalf("discoveryTimeout = %v, want >= 2m for slow >1.6MB index downloads", discoveryTimeout)
	}
	if catalogRefreshTimeout < 2*time.Minute {
		t.Fatalf("catalogRefreshTimeout = %v, want >= 2m for slow >1.6MB index refreshes", catalogRefreshTimeout)
	}
	if discoveryTimeout <= catalogClientTimeout || catalogRefreshTimeout <= catalogClientTimeout {
		t.Fatalf("total catalog timeouts (%v, %v) must exceed per-request client timeout (%v)", discoveryTimeout, catalogRefreshTimeout, catalogClientTimeout)
	}
	if releaseReadTimeout < catalogClientTimeout {
		t.Fatalf("releaseReadTimeout = %v, want >= %v", releaseReadTimeout, catalogClientTimeout)
	}
}

func TestDiscoverySlowLargeIndexSucceeds(t *testing.T) {
	// Stream a >1.6 MiB signed index over ~600ms while catalogClientTimeout is
	// only 250ms. The previous implementation aborted whenever the full index
	// body exceeded the per-request client timeout or the 15s discovery budget.
	withCatalogTimeouts(t, 250*time.Millisecond, 5*time.Second, 5*time.Second, 500*time.Millisecond)
	fx := newSlowMarketFixture(t, 60*time.Millisecond, 10)

	plans, err := fx.repo.ListPlans(t.Context(), flitai, "")
	check(t, err)
	if len(plans.Items) != fx.planCount {
		t.Fatalf("got %d plans, want %d", len(plans.Items), fx.planCount)
	}
	if fx.discoveries.Load() != 1 || fx.indexReads.Load() != 1 {
		t.Fatalf("expected 1 discovery and 1 index download, got discoveries=%d index=%d", fx.discoveries.Load(), fx.indexReads.Load())
	}

	// Subsequent reads use the persisted pin and signed streams without re-running discovery.
	page, err := fx.repo.CatalogPage(t.Context(), dto.CommunityCatalogQuery{Hub: flitai, Limit: 20}, dto.CommunityCatalogAccess{})
	check(t, err)
	if page.SyncFailed || page.Total != fx.planCount || fx.discoveries.Load() != 1 || fx.indexReads.Load() != 1 {
		t.Fatalf("unexpected follow-up catalog page: total=%d sync_failed=%v discoveries=%d index=%d", page.Total, page.SyncFailed, fx.discoveries.Load(), fx.indexReads.Load())
	}
}

func TestDiscoveryTimeoutDiagnosticsAndLogging(t *testing.T) {
	withCatalogTimeouts(t, 200*time.Millisecond, 700*time.Millisecond, 700*time.Millisecond, 300*time.Millisecond)
	fx := newSlowMarketFixture(t, 50*time.Millisecond, 10)

	t.Run("silent trust header times out at client budget", func(t *testing.T) {
		fx.logs.clear()
		fx.mode.Store("silent-trust")
		started := time.Now()
		_, err := fx.repo.ListPlans(t.Context(), "", "")
		elapsed := time.Since(started)
		assertTimeoutProductError(t, err)
		if elapsed > 600*time.Millisecond {
			t.Fatalf("silent trust took %v; expected client header timeout (~200ms)", elapsed)
		}
		recs := fx.logs.snapshot()
		if len(recs) == 0 || recs[0].Level != slog.LevelWarn || recs[0].Message != "marketplace discovery failed" {
			t.Fatalf("expected discovery failure WARN log, got %+v", recs)
		}
		if recs[0].Attrs["document"] != "catalog/trust.json" || recs[0].Attrs["timed_out"] != true || recs[0].Attrs["mode"] != flitai {
			t.Fatalf("unexpected discovery log attrs: %+v", recs[0].Attrs)
		}
	})

	t.Run("silent index header times out at client budget", func(t *testing.T) {
		fx.logs.clear()
		fx.mode.Store("silent-index")
		started := time.Now()
		_, err := fx.repo.ListPlans(t.Context(), flitai, "")
		elapsed := time.Since(started)
		assertTimeoutProductError(t, err)
		if elapsed > 600*time.Millisecond {
			t.Fatalf("silent index took %v; expected client header timeout (~200ms)", elapsed)
		}
		recs := fx.logs.snapshot()
		if len(recs) == 0 || recs[0].Level != slog.LevelWarn || recs[0].Message != "marketplace discovery failed" {
			t.Fatalf("expected discovery failure WARN log, got %+v", recs)
		}
		if recs[0].Attrs["document"] != "catalog/index.json" || recs[0].Attrs["timed_out"] != true || recs[0].Attrs["mode"] != flitai {
			t.Fatalf("unexpected silent index log attrs: %+v", recs[0].Attrs)
		}
	})

	t.Run("stalled index body times out at idle budget", func(t *testing.T) {
		fx.logs.clear()
		fx.mode.Store("stall-index")
		started := time.Now()
		_, _, err := fx.repo.PreviewOnline(t.Context(), 1, 1, dto.CommunityRelease{Hub: flitai, PlanID: "x", ReleaseID: "y"}, dto.CommunityCatalogAccess{Manage: true})
		elapsed := time.Since(started)
		assertTimeoutProductError(t, err)
		if elapsed > 600*time.Millisecond {
			t.Fatalf("stalled index took %v; expected idle read timeout (~200ms)", elapsed)
		}
		recs := fx.logs.snapshot()
		if len(recs) == 0 || recs[0].Attrs["document"] != "catalog/index.json" || recs[0].Attrs["timed_out"] != true {
			t.Fatalf("expected index stall WARN log, got %+v", recs)
		}
		if got, _ := recs[0].Attrs["bytes_read"].(int64); got <= 0 {
			t.Fatalf("expected bytes_read > 0 in stall log, got %+v", recs[0].Attrs)
		}
	})

	t.Run("trickle exceeding overall discovery budget times out", func(t *testing.T) {
		fx.logs.clear()
		fx.mode.Store("trickle-index")
		started := time.Now()
		_, err := fx.repo.ListPlans(t.Context(), flitai, "")
		elapsed := time.Since(started)
		assertTimeoutProductError(t, err)
		if elapsed < 500*time.Millisecond || elapsed > 2*time.Second {
			t.Fatalf("trickle discovery took %v; expected overall discoveryTimeout (~700ms)", elapsed)
		}
		recs := fx.logs.snapshot()
		if len(recs) == 0 || recs[0].Attrs["document"] != "catalog/index.json" || recs[0].Attrs["timed_out"] != true {
			t.Fatalf("expected trickle timeout WARN log, got %+v", recs)
		}
	})

	// Once the link recovers, discovery succeeds cleanly without stale failure state.
	fx.mode.Store("slow")
	withCatalogTimeouts(t, 250*time.Millisecond, 5*time.Second, 5*time.Second, 500*time.Millisecond)
	plans, err := fx.repo.ListPlans(t.Context(), flitai, "")
	check(t, err)
	if len(plans.Items) != fx.planCount {
		t.Fatalf("got %d plans after recovery, want %d", len(plans.Items), fx.planCount)
	}
}

func TestCatalogRefreshSlowLargeIndexAndStall(t *testing.T) {
	withCatalogTimeouts(t, 250*time.Millisecond, 5*time.Second, 5*time.Second, 500*time.Millisecond)
	fx := newSlowMarketFixture(t, 60*time.Millisecond, 10)

	// Complete initial discovery first.
	_, err := fx.repo.ListPlans(t.Context(), flitai, "")
	check(t, err)

	// Publish revision 2 of the >1.6 MiB index and stream it slower than catalogClientTimeout.
	fx.indexStage.Store(2)
	preview := fx.repo.current.Load().preview
	check(t, preview.refreshCatalog(t.Context(), flitai, refreshNow))

	page, err := fx.repo.CatalogPage(t.Context(), dto.CommunityCatalogQuery{Hub: flitai, Limit: 10}, dto.CommunityCatalogAccess{})
	check(t, err)
	if page.IndexRevision != 2 || page.SyncFailed {
		t.Fatalf("expected refreshed revision 2 without sync failure, got rev=%d sync_failed=%v", page.IndexRevision, page.SyncFailed)
	}

	// A stalled refresh times out at the idle budget and logs a structured warning.
	fx.logs.clear()
	fx.mode.Store("stall-index")
	started := time.Now()
	err = preview.refreshCatalog(t.Context(), flitai, refreshNow)
	elapsed := time.Since(started)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected DeadlineExceeded+ErrUnavailable, got %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("stalled refresh took %v; expected idle timeout (~250ms)", elapsed)
	}
	recs := fx.logs.snapshot()
	if len(recs) == 0 || recs[0].Message != "marketplace catalog refresh failed" || recs[0].Attrs["document"] != "catalog/index.json" || recs[0].Attrs["timed_out"] != true {
		t.Fatalf("expected refresh failure WARN log, got %+v", recs)
	}

	// Switching the repository offline aborts an active slow index transfer promptly.
	fx.mode.Store("trickle-index")
	beforeTrickle := fx.indexReads.Load()
	done := make(chan error, 1)
	go func() {
		done <- preview.refreshCatalog(t.Context(), flitai, refreshNow)
	}()
	waitFor(t, "trickle refresh to start", func() bool { return fx.indexReads.Load() > beforeTrickle })
	started = time.Now()
	_, err = fx.repo.SetRepository(t.Context(), dto.TemplateRepositoryUpdate{Revision: fx.repo.Settings().Revision, Mode: offline}, nil)
	check(t, err)
	if err = <-done; !errors.Is(err, ErrOffline) {
		t.Fatalf("expected ErrOffline when switched off mid-transfer, got %v", err)
	}
	if time.Since(started) > time.Second {
		t.Fatalf("switching offline did not abort active index transfer promptly (%v)", time.Since(started))
	}
}

func TestCatalogPageTimeoutWithoutCachePreservesReason(t *testing.T) {
	withCatalogTimeouts(t, 200*time.Millisecond, 700*time.Millisecond, 700*time.Millisecond, 300*time.Millisecond)
	a := newAuthority(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	tr := outbound.TransportWithRoute(func() (outbound.Route, error) {
		return outbound.Route{Direct: true}, nil
	}, func() []string { return []string{"127.0.0.1"} })
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	t.Cleanup(tr.CloseIdleConnections)

	a.hub.Endpoint = server.URL
	db := testDB(t, ":memory:")
	svc, err := New(db, []Hub{a.hub}, func() bool { return true }, tr)
	check(t, err)
	svc.now = func() time.Time { return testNow }
	p := NewPreviews(svc, db, nil)

	_, err = p.CatalogPage(t.Context(), dto.CommunityCatalogQuery{Hub: flitai, Limit: 10}, dto.CommunityCatalogAccess{})
	assertTimeoutProductError(t, err)
}
