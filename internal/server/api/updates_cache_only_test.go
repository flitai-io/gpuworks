package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/distribution"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/version"
)

func TestUpdatesCacheOnlyReturnsLocalInfoImmediatelyWhileRemoteIsBlocked(t *testing.T) {
	run := newImageManifestRun(t)
	channel := newTestChannel(t)
	channel.publishImageCatalog([]byte(upstreamManifest))
	archive, digest := templateUpdateFixture(t)
	channel.publishTemplateCatalog(archive, digest, inferencecatalog.PackageSchemaVersion)
	if err := run.store.RecordImageCatalogImport("2026-10-08.11111111", false); err != nil {
		t.Fatal(err)
	}

	started, release := make(chan struct{}), make(chan struct{})
	var startOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	blocking := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(started) })
		select {
		case <-release:
			channel.serve(w, r)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(blocking.Close)

	notices := &fakeNotices{}
	run.deps.Notices = notices
	run.deps.Outside = channel.sources()
	run.deps.Outside.Channel.Sources = []string{blocking.URL}
	run.deps.Outside.Channel.IndexTimeout = time.Minute
	run.router = Router(run.deps)

	// Start a slow remote check in the background, holding the probe in flight.
	remoteDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { remoteDone <- run.do(http.MethodGet, "/api/v1/updates", "", "") }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("blocked remote check never reached source")
	}
	noticesBefore := notices.refreshes

	// cache_only=true must answer immediately with local info and check_pending=true
	// without waiting on the in-flight probe or starting another outbound request.
	start := time.Now()
	rec := run.do(http.MethodGet, "/api/v1/updates?cache_only=true", "", "")
	if waited := time.Since(start); waited > 500*time.Millisecond {
		t.Fatalf("cache_only took %s while remote source was blocked", waited)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("cache_only = %d %s", rec.Code, rec.Body.String())
	}
	var initial dto.UpdateStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if !initial.CheckPending || initial.Available || !initial.AutoCheck || !initial.HasChannel {
		t.Fatalf("cache_only initial = %+v", initial)
	}
	if initial.Server.Current != version.Version || initial.ImageCatalog.Current != "2026-10-08.11111111" {
		t.Fatalf("cache_only lost local version info: %+v", initial)
	}
	if notices.refreshes != noticesBefore {
		t.Fatalf("cache_only refreshed notices (%d -> %d)", noticesBefore, notices.refreshes)
	}

	// Once the remote check finishes, cache_only returns the full cached result
	// with check_pending omitted.
	unblock()
	select {
	case remoteRec := <-remoteDone:
		if remoteRec.Code != http.StatusOK {
			t.Fatalf("remote check = %d %s", remoteRec.Code, remoteRec.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("remote check did not finish")
	}

	rec = run.do(http.MethodGet, "/api/v1/updates?cache_only=true", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("warm cache_only = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"check_pending"`) {
		t.Fatalf("fresh cache_only must omit check_pending: %s", rec.Body.String())
	}
	var warm dto.UpdateStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &warm); err != nil {
		t.Fatal(err)
	}
	if !warm.Available || warm.CheckPending || warm.Server.Latest != "rel-0001" || !warm.TemplateCatalog.Compatible {
		t.Fatalf("warm cache_only = %+v", warm)
	}
}

func TestUpdatesCacheOnlyMarksCheckPendingWhenTemplateCompatibilityUnchecked(t *testing.T) {
	run := newImageManifestRun(t)
	channel := newTestChannel(t)
	archive, digest := templateUpdateFixture(t)
	channel.publishTemplateCatalog(archive, digest, inferencecatalog.PackageSchemaVersion)
	run.useChannel(channel)

	// Prefetch warms only the signed index, not the template catalog archive.
	rec := httptest.NewRecorder()
	run.router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/updates/prefetch", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("prefetch = %d", rec.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r := run.do(http.MethodGet, "/api/v1/updates?cache_only=true", "", "")
		var s dto.UpdateStatus
		if r.Code == http.StatusOK && json.Unmarshal(r.Body.Bytes(), &s) == nil && s.Available {
			if !s.CheckPending {
				t.Fatalf("prefetched index without template check must report check_pending=true: %+v", s)
			}
			if !s.TemplateCatalog.UpdateAvailable || s.TemplateCatalog.Compatible || !s.TemplateCatalog.CheckPending {
				t.Fatalf("unchecked template update must report check_pending=true and compatible=false: %+v", s.TemplateCatalog)
			}
			if got := strings.Join(channel.requested(), ","); got != "nightly/index.json" {
				t.Fatalf("cache_only downloaded template archive: %s", got)
			}
			// Completing the remote check downloads & validates the template archive.
			full := getUpdateStatus(t, run)
			if full.CheckPending || full.TemplateCatalog.CheckPending || !full.TemplateCatalog.Compatible {
				t.Fatalf("full check = %+v", full)
			}
			// Subsequent cache_only is fully warm and no longer pending.
			after := run.do(http.MethodGet, "/api/v1/updates?cache_only=true", "", "")
			var warm dto.UpdateStatus
			if after.Code != http.StatusOK || json.Unmarshal(after.Body.Bytes(), &warm) != nil || warm.CheckPending || warm.TemplateCatalog.CheckPending || !warm.TemplateCatalog.Compatible {
				t.Fatalf("cache_only after full check = %d %s", after.Code, after.Body.String())
			}
			if len(channel.requested()) != 2 {
				t.Fatalf("warm cache_only made extra requests: %v", channel.requested())
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("prefetch did not warm index cache in time")
}

func TestUpdatesCacheOnlyHonorsAutoCheckOffAndNoChannel(t *testing.T) {
	t.Run("auto_check off", func(t *testing.T) {
		run, channel := reportingRun(t, &autoCheckServer{manual: true, id: "0123456789abcdef"})
		rec := run.do(http.MethodGet, "/api/v1/updates?cache_only=true", "", "")
		var status dto.UpdateStatus
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &status) != nil {
			t.Fatalf("cache_only = %d %s", rec.Code, rec.Body.String())
		}
		if status.AutoCheck || status.CheckPending || status.Available || len(channel.requested()) != 0 {
			t.Fatalf("auto_check off cache_only = %+v, requests %v", status, channel.requested())
		}
	})
	t.Run("no online channel", func(t *testing.T) {
		run, asked, _ := noChannelRun(t)
		rec := run.do(http.MethodGet, "/api/v1/updates?cache_only=true", "", "")
		var status dto.UpdateStatus
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &status) != nil {
			t.Fatalf("cache_only = %d %s", rec.Code, rec.Body.String())
		}
		if status.HasChannel || status.CheckPending || status.UnavailableReason != distribution.ReasonNoChannel || len(asked()) != 0 {
			t.Fatalf("no_channel cache_only = %+v, asked %v", status, asked())
		}
	})
}

func TestUpdatesCacheOnlyStaleAndNonSourcesErrorCache(t *testing.T) {
	seedCache := func(t *testing.T, cache *distribution.CheckCache, channel string, at time.Time, fetched *distribution.Fetched, err error) {
		t.Helper()
		v := reflect.ValueOf(cache).Elem()
		set := func(name string, val any) {
			f := v.FieldByName(name)
			ptr := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
			if val == nil {
				ptr.Set(reflect.Zero(f.Type()))
			} else {
				ptr.Set(reflect.ValueOf(val))
			}
		}
		set("channel", channel)
		set("at", at)
		set("fetched", fetched)
		set("err", err)
	}

	t.Run("expired cached probe reports check_pending while keeping snapshot", func(t *testing.T) {
		run := newImageManifestRun(t)
		channel := newTestChannel(t)
		run.useChannel(channel)
		h := &apiHandlers{d: run.deps}
		fetched, err, _ := h.updates.Probe(t.Context(), h.d.Outside.channel(), "nightly", false, nil)
		if err != nil || fetched == nil {
			t.Fatalf("seed probe = %+v, %v", fetched, err)
		}
		// Expire the cached probe past CheckTTL.
		seedCache(t, &h.updates, "nightly", time.Now().UTC().Add(-distribution.CheckTTL-time.Minute), fetched, nil)
		rec := httptest.NewRecorder()
		h.getUpdates(rec, httptest.NewRequest(http.MethodGet, "/api/v1/updates?cache_only=true", nil))
		var status dto.UpdateStatus
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &status) != nil {
			t.Fatalf("stale cache_only = %d %s", rec.Code, rec.Body.String())
		}
		if !status.CheckPending || !status.Available || status.Server.Latest != "rel-0001" {
			t.Fatalf("stale cache_only must keep snapshot and mark check_pending=true: %+v", status)
		}
	})

	t.Run("cached non-SourcesError with auto_check on sets check_pending", func(t *testing.T) {
		run := newImageManifestRun(t)
		channel := newTestChannel(t)
		run.useChannel(channel)
		h := &apiHandlers{d: run.deps}
		seedCache(t, &h.updates, "nightly", time.Now().UTC(), nil, errors.New("unexpected proxy failure"))
		rec := httptest.NewRecorder()
		h.getUpdates(rec, httptest.NewRequest(http.MethodGet, "/api/v1/updates?cache_only=true", nil))
		var status dto.UpdateStatus
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &status) != nil {
			t.Fatalf("cache_only = %d %s", rec.Code, rec.Body.String())
		}
		if !status.CheckPending || status.Available {
			t.Fatalf("expected check_pending=true for cached non-SourcesError with auto_check on: %+v", status)
		}
	})

	t.Run("cached non-SourcesError with auto_check off sets unavailable_reason", func(t *testing.T) {
		run, _ := reportingRun(t, &autoCheckServer{manual: true, id: "0123456789abcdef"})
		h := &apiHandlers{d: run.deps}
		seedCache(t, &h.updates, "nightly", time.Now().UTC(), nil, errors.New("unexpected proxy failure"))
		rec := httptest.NewRecorder()
		h.getUpdates(rec, httptest.NewRequest(http.MethodGet, "/api/v1/updates?cache_only=true", nil))
		var status dto.UpdateStatus
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &status) != nil {
			t.Fatalf("cache_only = %d %s", rec.Code, rec.Body.String())
		}
		if status.CheckPending || status.Available || status.UnavailableReason != distribution.ReasonUnreachable {
			t.Fatalf("expected unavailable_reason=unreachable for cached non-SourcesError with auto_check off: %+v", status)
		}
	})
}

func TestUpdatesCheckPendingWireContract(t *testing.T) {
	pending := dto.UpdateStatus{
		Channel: "nightly", HasChannel: true, AutoCheck: true, CheckPending: true,
		Sources:         []dto.UpdateSourceStatus{},
		Server:          dto.ServerUpdate{Current: "r1"},
		ImageCatalog:    dto.CatalogUpdate{Current: "i1", Compatible: true},
		TemplateCatalog: dto.CatalogUpdate{Current: "t1", Latest: "t2", UpdateAvailable: true, Compatible: false, CheckPending: true},
	}
	wire, err := json.Marshal(pending)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"channel":"nightly","channel_editable":false,"has_channel":true,"auto_check":true,"check_pending":true,"checked_at":"0001-01-01T00:00:00Z","available":false,"sources":[],` +
		`"server":{"current_build":{"version":"","kind":""},"current":"r1","update_available":false,"installable":false,"self_upgrade":false},` +
		`"image_catalog":{"current":"i1","update_available":false,"compatible":true},` +
		`"template_catalog":{"current":"t1","latest":"t2","update_available":true,"compatible":false,"check_pending":true}}`
	if string(wire) != want {
		t.Fatalf("pending wire =\n%s\nwant\n%s", wire, want)
	}
	settled := pending
	settled.CheckPending = false
	settled.TemplateCatalog.CheckPending = false
	settledWire, err := json.Marshal(settled)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(settledWire), "check_pending") {
		t.Fatalf("settled status must omit check_pending: %s", settledWire)
	}
}
