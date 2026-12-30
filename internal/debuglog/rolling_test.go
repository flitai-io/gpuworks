package debuglog

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gpuworks.ai/gpuworks/internal/logthrottle"
)

func TestRollingDebugKeepsFailureIdentityAndSecretsOffDisk(t *testing.T) {
	dir := t.TempDir()
	r, err := NewRolling(dir, true, 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	var ordinary bytes.Buffer
	logger, tee, _ := NewLogger(slog.NewTextHandler(&ordinary, nil), logthrottle.Options{MaxKinds: 2, Limit: 1, DebugLimit: 1, Identity: []string{"code"}})
	tee.SetRolling(r)
	if Detailed(t.Context(), logger) {
		t.Fatal("background retention enabled expensive successful-operation tracing")
	}
	log := logger.With("component", "proxy")
	start := time.Now()
	for i := range 60 {
		log.Debug("body copied", "id", i, "upstream_status", 200)
	}
	log.Debug("body copied", "id", "failed", "upstream_status", 503,
		"err", fmt.Errorf("HEAD https://mirror.test/obj?X-Amz-Signature=hiddenSignature"), "host", "ssh://user:hiddenPassword@node.test", "token", "hiddenToken")
	log.WithGroup("credential").With("value", "hiddenGroup").Debug("nested credential", "field", "hiddenGroup")
	log.Warn("same warning", "code", "A")
	log.Warn("same warning", "code", "B")
	var window bytes.Buffer
	if err := r.WriteLogs(t.Context(), start, time.Now(), &window); err != nil {
		t.Fatal(err)
	}
	if strings.Count(window.String(), "upstream_status=200") != 60 || !strings.Contains(window.String(), "upstream_status=503") || !strings.Contains(window.String(), "component=proxy") {
		t.Fatalf("missing rolling records: %s", window.String())
	}
	if strings.Contains(ordinary.String(), "body copied") || strings.Count(ordinary.String(), "same warning") != 2 || strings.Contains(window.String(), "same warning") {
		t.Fatalf("output routing, ordinary=%s, rolling=%s", ordinary.String(), window.String())
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		b, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"hiddenSignature", "hiddenPassword", "hiddenToken", "hiddenGroup"} {
			if bytes.Contains(b, []byte(secret)) {
				t.Fatalf("%s reached %s", secret, entry.Name())
			}
		}
	}
}

func TestSessionDenoisingLeavesRollingDebugIndependent(t *testing.T) {
	r, err := NewRolling(t.TempDir(), true, AgentMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	log, tee, _ := NewLogger(slog.DiscardHandler, logthrottle.Options{})
	tee.SetRolling(r)
	tee.SetSessionFilter(func() SessionFilter { return NewPollDenoiseFilter(time.Minute) })
	path := filepath.Join(t.TempDir(), "session.log")
	start := time.Now()
	if err := tee.Start("s1", path, start.Add(time.Hour), 1<<20); err != nil {
		t.Fatal(err)
	}
	const poll = "collecting host sysinfo"
	log.Debug(poll)
	log.Debug(poll)
	tee.Stop("s1")
	log.Debug(poll)
	if session := read(t, path); strings.Count(session, poll) != 1 || !strings.Contains(session, "suppressed=1") {
		t.Fatalf("session should summarize repeated polls: %s", session)
	}
	var window bytes.Buffer
	if err := r.WriteLogs(t.Context(), start, time.Now(), &window); err != nil {
		t.Fatal(err)
	}
	if strings.Count(window.String(), poll) != 3 || strings.Contains(window.String(), "suppressed=") {
		t.Fatalf("session filtering changed the rolling log: %s", window.String())
	}
}

func TestRollingEvictsOldestSegmentAndExpiresLegacyFilesWithoutExportingThem(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		legacy := fmt.Sprintf("%019d.request.1.req.12345.jsonl", now.UnixNano())
		if err := os.WriteFile(filepath.Join(dir, legacy), []byte("time="+now.Format(time.RFC3339Nano)+" level=DEBUG msg=legacy-sensitive\n"), 0600); err != nil {
			t.Fatal(err)
		}
		r, err := NewRolling(dir, true, 12<<10)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if err := r.Configure(true, time.Minute, 12<<10); err != nil {
			t.Fatal(err)
		}
		log := slog.New(newRollingHandler(r.queue))
		log.Debug("historical")
		read := func() string {
			t.Helper()
			var out bytes.Buffer
			if err := r.WriteLogs(t.Context(), now, time.Now(), &out); err != nil {
				t.Fatal(err)
			}
			return out.String()
		}
		if got := read(); strings.Contains(got, "legacy-sensitive") || !strings.Contains(got, "historical") {
			t.Fatal(got)
		}
		for i := 0; i < 2; i++ {
			time.Sleep(10 * time.Second)
			log.Debug("newer", "i", i, "detail", strings.Repeat("x", 4100))
			if err := r.flush(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if got := read(); !strings.Contains(got, "newer") || strings.Contains(got, "historical") {
			t.Fatal(got)
		}
		if _, err := os.Stat(filepath.Join(dir, legacy)); !os.IsNotExist(err) {
			t.Fatalf("old exchange not evicted at capacity: %v", err)
		}
		time.Sleep(time.Minute + time.Nanosecond)
		synctest.Wait()
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 || entries[0].Name() != "policy.json" {
			t.Fatalf("expired files on disk: %v, %v", entries, err)
		}
	})
}

func TestLegacyExchangeExpiresWhileBackgroundWritingIsOff(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		path := filepath.Join(dir, fmt.Sprintf("%019d.request.7.req.12345.jsonl", now.UnixNano()))
		if err := os.WriteFile(path, []byte("legacy"), 0600); err != nil {
			t.Fatal(err)
		}
		r, err := NewRolling(dir, false, AgentMaxBytes)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		time.Sleep(MaxRetention + time.Nanosecond)
		synctest.Wait()
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expired legacy request remained on disk: %v", err)
		}
	})
}

func TestRollingDisableStopsWritesEvenIfPersistenceFailsAndRetriesTheSamePolicy(t *testing.T) {
	dir := t.TempDir()
	open := func(enabled bool) *Rolling {
		t.Helper()
		r, err := NewRolling(dir, enabled, AgentMaxBytes)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := open(true)
	if err := r.Configure(true, 15*time.Minute, AgentMaxBytes); err != nil {
		t.Fatal(err)
	}
	tee := New(slog.DiscardHandler)
	tee.SetRolling(r)
	log := slog.New(tee)
	start := time.Now()
	log.Debug("before-disable")
	if err := r.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	block := filepath.Join(dir, "policy.json.new")
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.Configure(false, 15*time.Minute, AgentMaxBytes); err == nil || r.Enabled() {
		t.Fatalf("failed disable: enabled=%v, err=%v", r.Enabled(), err)
	}
	log.Debug("after-disable")
	var out bytes.Buffer
	if err := r.WriteLogs(t.Context(), start, time.Now(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "before-disable") || strings.Contains(out.String(), "after-disable") {
		t.Fatal(out.String())
	}
	r.Close()
	r = open(false)
	if r.Enabled() {
		t.Fatal("restarted agent wrote under its stale enabled policy before reconnecting")
	}
	if err := r.Configure(false, 15*time.Minute, AgentMaxBytes); err == nil {
		t.Fatal("identical disable skipped persistence retry")
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if err := r.Configure(false, 15*time.Minute, AgentMaxBytes); err != nil {
		t.Fatal(err)
	}
	r.Close()
	r = open(true)
	defer r.Close()
	if r.Enabled() {
		t.Fatal("durable opt-out was lost after restart")
	}
}

func TestRollingCorruptCacheWaitsForAndPersistsValidPolicy(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "policy.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := NewRolling(dir, true, AgentMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	if r.Enabled() {
		t.Fatal("invalid cached policy allowed writes")
	}
	if err := r.Configure(true, 10*time.Minute, AgentMaxBytes); err != nil {
		t.Fatal(err)
	}
	r.Close()
	r, err = NewRolling(dir, true, ServerMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if !r.Enabled() || r.retention != 10*time.Minute || r.maxBytes != AgentMaxBytes {
		t.Fatal("authoritative policy did not replace corrupt cache")
	}
}

func TestRollingConcurrentCaptureAndSnapshotsStayWithinBudget(t *testing.T) {
	r, err := NewRolling(t.TempDir(), true, 8192)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	var wg sync.WaitGroup
	var unexpected atomic.Bool
	for range 8 {
		wg.Go(func() {
			for range 60 {
				slog.New(newRollingHandler(r.queue)).Debug("gateway failed", "upstream_status", 503)
				if err := r.WriteLogs(context.Background(), time.Now().Add(-time.Hour), time.Now(), io.Discard); err != nil {
					unexpected.Store(true)
				}
			}
		})
	}
	wg.Wait()
	if err := r.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, e := range entries {
		stat, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		total += chargedBytes(stat.Size())
	}
	if unexpected.Load() || total > 8192 {
		t.Fatalf("concurrent snapshot error=%t, size=%d", unexpected.Load(), total)
	}
}

func TestRollingShrinkFreesOnlyExcessLogsBeforePersistingAndEnabling(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for i := range 3 {
		name := fmt.Sprintf("%019d.log.%d.log", now.Add(time.Duration(i-3)*time.Minute).UnixNano(), i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("record"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(dir, "unrelated.log")
	if err := os.WriteFile(other, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := NewRolling(dir, false, 12<<10)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	block := filepath.Join(dir, "policy.json.new")
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.Configure(true, time.Hour, 4096); err == nil || r.Enabled() {
		t.Fatalf("failed policy write enabled logging: %v, %v", r.Enabled(), err)
	}
	logs, err := filepath.Glob(filepath.Join(dir, "*.log.*.log"))
	if err != nil || len(logs) != 1 || !strings.HasSuffix(logs[0], ".2.log") {
		t.Fatalf("shrink failed to release only the two oldest logs: %v, %v", logs, err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("shrink removed unrelated file: %v", err)
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if err := r.Configure(true, time.Hour, 4096); err != nil || !r.Enabled() {
		t.Fatalf("retry did not persist and enable policy: %v, %v", r.Enabled(), err)
	}
}
