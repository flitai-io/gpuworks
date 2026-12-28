package opsstats

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/uxrecord"
)

func sampleUsageRec(at time.Time, key uint) uxrecord.Request {
	return uxrecord.Request{
		ReceivedMS: at.UnixMilli(), EndMS: 20,
		TenantID: 1, APIKeyID: key, UserID: 2, DeploymentID: 3, Source: uxrecord.SourceAPI,
		Usage: true, PromptTokens: 16, CompletionTokens: 8, ReasoningTokens: uxrecord.Unknown, CachedTokens: uxrecord.Unknown,
	}
}

func TestUsageSpoolByteAndFileCapsAndResumeAfterFlush(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)

	t.Run("byte cap skips disk writes and resumes after flush", func(t *testing.T) {
		dir := t.TempDir()
		st := newIdempotentFakeStore(now)
		svc1 := newSpoolTestService(t, dir, st, &now)
		// Allow header (8B) + exactly 2 records (128B) = 136B.
		svc1.spool.maxBytes = usageSpoolHeaderSize + 2*usageSpoolRecordSize
		svc1.StartTokenWrites(ctx, func() int64 { return 0 })

		for range 5 {
			svc1.ObserveRequest(sampleUsageRec(now, 9))
		}
		// In-memory accumulator holds all 5; spool on disk holds only 2.
		entries, err := os.ReadDir(filepath.Join(dir, usageSpoolDirName))
		if err != nil || len(entries) != 1 {
			t.Fatalf("entries = %v, %v; want 1 active segment", entries, err)
		}
		info, err := entries[0].Info()
		if err != nil {
			t.Fatal(err)
		}
		if want := int64(usageSpoolHeaderSize + 2*usageSpoolRecordSize); info.Size() != want {
			t.Fatalf("spool file size = %d, want capped %d", info.Size(), want)
		}

		// Flush commits all 5 from memory and removes the spool file,
		// freeing byte budget so subsequent requests write to disk again.
		if err := svc1.FlushUsage(ctx, false); err != nil {
			t.Fatal(err)
		}
		if reqs, _, _ := st.totalRequests(); reqs != 5 {
			t.Fatalf("requests after flush = %d, want 5", reqs)
		}
		// Now observe 2 more requests and simulate SIGKILL.
		for range 2 {
			svc1.ObserveRequest(sampleUsageRec(now, 9))
		}
		now = now.Add(5 * time.Second)
		svc2 := newSpoolTestService(t, dir, st, &now)
		svc2.StartTokenWrites(ctx, func() int64 { return 0 })
		if reqs, _, _ := st.totalRequests(); reqs != 7 {
			t.Fatalf("requests after resume+crash recovery = %d, want 7", reqs)
		}
	})

	t.Run("file cap blocks new segment creation until old files are removed", func(t *testing.T) {
		dir := t.TempDir()
		spoolDir := filepath.Join(dir, usageSpoolDirName)
		if err := os.MkdirAll(spoolDir, 0o700); err != nil {
			t.Fatal(err)
		}
		// Seed 2 existing active segments on disk.
		for i := 1; i <= 2; i++ {
			sp, err := openUsageSpool(spoolDir, "prev", slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			sp.seq = uint64(i - 1)
			sp.Append(sampleUsageRec(now, 4))
			sp.Close()
		}

		st := newIdempotentFakeStore(now)
		svc := newSpoolTestService(t, dir, st, &now)
		svc.spool.maxFiles = 2
		// At file cap: Append must skip creating a 3rd file.
		svc.ObserveRequest(sampleUsageRec(now, 5))
		entries, err := os.ReadDir(spoolDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 {
			t.Fatalf("spool file count at cap = %d, want 2", len(entries))
		}
		// Recovering removes the 2 old files, dropping curFiles to 0 so
		// new Append creates a file again.
		if err := svc.RecoverUsageSpool(ctx); err != nil {
			t.Fatal(err)
		}
		svc.ObserveRequest(sampleUsageRec(now, 5))
		entries, err = os.ReadDir(spoolDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 {
			t.Fatalf("spool file count after recovery + append = %d, want 1", len(entries))
		}
	})
}

func TestUsageSpoolSealDoesNotHoldUsageGateDuringRename(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)
	st := newIdempotentFakeStore(now)
	ctx := context.Background()

	svc := newSpoolTestService(t, dir, st, &now)
	svc.StartTokenWrites(ctx, func() int64 { return 0 })
	svc.ObserveRequest(sampleUsageRec(now, 1))

	var renameCalled atomic.Bool
	svc.spool.rename = func(oldpath, newpath string) error {
		renameCalled.Store(true)
		// If usageGate.Lock() were still held across os.Rename, this
		// ObserveRequest (which acquires usageGate.RLock()) would deadlock.
		done := make(chan struct{})
		go func() {
			svc.ObserveRequest(sampleUsageRec(now, 2))
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("ObserveRequest blocked while SealDetached called rename: usageGate.Lock() was held across filesystem syscall")
		}
		return os.Rename(oldpath, newpath)
	}

	if err := svc.FlushUsage(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !renameCalled.Load() {
		t.Fatal("expected rename to be called during FlushUsage")
	}
	// First flush wrote req 1; second flush writes req 2 observed during rename.
	if reqs, _, _ := st.totalRequests(); reqs != 1 {
		t.Fatalf("requests after first flush = %d, want 1", reqs)
	}
	if err := svc.FlushUsage(ctx, false); err != nil {
		t.Fatal(err)
	}
	if reqs, _, _ := st.totalRequests(); reqs != 2 {
		t.Fatalf("requests after second flush = %d, want 2", reqs)
	}
}

func TestUsageSpoolTransientReadErrorRetainsSegmentsForRetry(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 0o000 does not block root reads")
	}
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)

	t.Run("unreadable active segment is kept for retry and recovered once readable", func(t *testing.T) {
		dir := t.TempDir()
		st := newIdempotentFakeStore(now)

		svc1 := newSpoolTestService(t, dir, st, &now)
		svc1.ObserveRequest(sampleUsageRec(now, 1))
		activePath := svc1.spool.activePath
		_ = svc1.spool.activeFile.Close()

		if err := os.Chmod(activePath, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(activePath, 0o600) })

		svc2 := newSpoolTestService(t, dir, st, &now)
		if err := svc2.RecoverUsageSpool(ctx); err == nil {
			t.Fatal("expected transient read error on chmod 000 active segment")
		}
		if _, err := os.Stat(activePath); err != nil {
			t.Fatalf("unreadable active segment was deleted instead of kept for retry: %v", err)
		}
		if !svc2.spool.HasPendingRecovery() {
			t.Fatal("expected unreadable active segment to remain in toRecover")
		}

		if err := os.Chmod(activePath, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := svc2.RecoverUsageSpool(ctx); err != nil {
			t.Fatalf("retry after restoring permissions failed: %v", err)
		}
		if reqs, _, _ := st.totalRequests(); reqs != 1 {
			t.Fatalf("recovered requests = %d, want 1", reqs)
		}
	})

	t.Run("unreadable flushing segment keeps all segments of that writer without advancing LastFlushMS", func(t *testing.T) {
		dir := t.TempDir()
		spoolDir := filepath.Join(dir, usageSpoolDirName)
		sp, err := openUsageSpool(spoolDir, "writerA", slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		sp.Append(sampleUsageRec(now, 1))
		d1 := sp.DetachActive()
		s1 := sp.SealDetached(d1, 1000, true)
		sp.Append(sampleUsageRec(now, 2))
		d2 := sp.DetachActive()
		s2 := sp.SealDetached(d2, 2000, true)
		if len(s1) != 1 || len(s2) != 1 {
			t.Fatalf("expected 2 sealed segments, got %v / %v", s1, s2)
		}

		if err := os.Chmod(s2[0].flushing, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(s2[0].flushing, 0o600) })

		st := newIdempotentFakeStore(now)
		svc := newSpoolTestService(t, dir, st, &now)
		if err := svc.RecoverUsageSpool(ctx); err == nil {
			t.Fatal("expected transient read error on chmod 000 flushing segment")
		}
		// Neither file deleted and writerA's LastFlushMS was NOT advanced.
		if _, err := os.Stat(s1[0].flushing); err != nil {
			t.Fatalf("sibling flushing segment deleted prematurely: %v", err)
		}
		if _, err := os.Stat(s2[0].flushing); err != nil {
			t.Fatalf("unreadable flushing segment deleted: %v", err)
		}
		if _, exists := st.writers["writerA"]; exists {
			t.Fatal("writerA LastFlushMS must not advance while one of its segments failed to read")
		}

		if err := os.Chmod(s2[0].flushing, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := svc.RecoverUsageSpool(ctx); err != nil {
			t.Fatalf("retry failed: %v", err)
		}
		if reqs, _, _ := st.totalRequests(); reqs != 2 {
			t.Fatalf("recovered requests = %d, want 2", reqs)
		}
	})
}

func TestUsageSpoolSealRenameFailureCommitsAndUnsealsCleanly(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)

	t.Run("commit deletes non-renamed active segment without leaking or double counting", func(t *testing.T) {
		dir := t.TempDir()
		st := newIdempotentFakeStore(now)
		svc1 := newSpoolTestService(t, dir, st, &now)
		svc1.StartTokenWrites(ctx, func() int64 { return 0 })
		svc1.ObserveRequest(sampleUsageRec(now, 1))
		svc1.spool.rename = func(string, string) error { return errors.New("injected rename failure") }

		if err := svc1.FlushUsage(ctx, false); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(filepath.Join(dir, usageSpoolDirName))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected 0 leftover spool files after commit despite rename failure, got %d", len(entries))
		}
		// Restart must not double-count.
		svc2 := newSpoolTestService(t, dir, st, &now)
		svc2.StartTokenWrites(ctx, func() int64 { return 0 })
		if reqs, _, _ := st.totalRequests(); reqs != 1 {
			t.Fatalf("requests after restart = %d, want 1", reqs)
		}
	})

	t.Run("rollback restores non-renamed active segment and next flush commits once", func(t *testing.T) {
		dir := t.TempDir()
		st := newIdempotentFakeStore(now)
		svc1 := newSpoolTestService(t, dir, st, &now)
		svc1.StartTokenWrites(ctx, func() int64 { return 0 })
		svc1.ObserveRequest(sampleUsageRec(now, 1))
		svc1.spool.rename = func(string, string) error { return errors.New("injected rename failure") }
		st.failNext = fmt.Errorf("%w: database locked", ErrTokenWriteRolledBack)

		if err := svc1.FlushUsage(ctx, false); !errors.Is(err, ErrTokenWriteRolledBack) {
			t.Fatalf("err = %v, want ErrTokenWriteRolledBack", err)
		}
		entries, err := os.ReadDir(filepath.Join(dir, usageSpoolDirName))
		if err != nil || len(entries) != 1 {
			t.Fatalf("expected 1 active file retained after rollback, got %d (%v)", len(entries), err)
		}
		// Now restore rename and flush cleanly.
		svc1.spool.rename = os.Rename
		if err := svc1.FlushUsage(ctx, false); err != nil {
			t.Fatal(err)
		}
		if reqs, _, _ := st.totalRequests(); reqs != 1 {
			t.Fatalf("requests = %d, want 1", reqs)
		}
		entries, err = os.ReadDir(filepath.Join(dir, usageSpoolDirName))
		if err != nil || len(entries) != 0 {
			t.Fatalf("expected 0 leftover files after retry flush, got %d (%v)", len(entries), err)
		}
	})
}

func TestUsageSpoolRecoveryStopsOnErrStopWriteNotSent(t *testing.T) {
	dir := t.TempDir()
	spoolDir := filepath.Join(dir, usageSpoolDirName)
	now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)

	// Create 2 flushing segments (different writers) + 1 active segment.
	for _, w := range []string{"writer1", "writer2"} {
		sp, err := openUsageSpool(spoolDir, w, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		sp.Append(sampleUsageRec(now, 1))
		d := sp.DetachActive()
		_ = sp.SealDetached(d, 1000, true)
	}
	spAct, err := openUsageSpool(spoolDir, "writer3", slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	spAct.Append(sampleUsageRec(now, 2))
	spAct.Close()

	st := newIdempotentFakeStore(now)
	svc := newSpoolTestService(t, dir, st, &now)
	var writeCalls atomic.Int32
	svc.SetTokenWriters(func(context.Context, TokenFlush) (TokenFlushResult, error) {
		writeCalls.Add(1)
		return TokenFlushResult{}, errors.Join(ErrTokenWriteRolledBack, ErrStopWriteNotSent)
	}, nil)

	err = svc.RecoverUsageSpool(context.Background())
	if !errors.Is(err, ErrStopWriteNotSent) {
		t.Fatalf("err = %v, want ErrStopWriteNotSent", err)
	}
	if got := writeCalls.Load(); got != 1 {
		t.Fatalf("RecoverUsageSpool made %d write calls after ErrStopWriteNotSent, want 1", got)
	}
	if !svc.tokens.isFinalGivenUp() {
		t.Fatal("expected finalGivenUp to be set after ErrStopWriteNotSent")
	}
	// All 3 segments remain on disk for the next startup.
	entries, err := os.ReadDir(spoolDir)
	if err != nil || len(entries) != 3 {
		t.Fatalf("leftover segments = %d (%v), want 3", len(entries), err)
	}
	// Subsequent FinalFlush must make zero additional token write calls.
	svc.FinalFlush()
	if got := writeCalls.Load(); got != 1 {
		t.Fatalf("FinalFlush made additional token writes after ErrStopWriteNotSent: total=%d, want 1", got)
	}
}

func TestUsageSpoolActiveRecoveryUnsealsOnRollback(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)
	st := newIdempotentFakeStore(now)
	ctx := context.Background()

	svc1 := newSpoolTestService(t, dir, st, &now)
	svc1.ObserveRequest(sampleUsageRec(now, 1))
	origBase := filepath.Base(svc1.spool.activePath)
	_ = svc1.spool.activeFile.Close()

	svc2 := newSpoolTestService(t, dir, st, &now)
	st.failNext = fmt.Errorf("%w: transient lock", ErrTokenWriteRolledBack)
	if err := svc2.RecoverUsageSpool(ctx); !errors.Is(err, ErrTokenWriteRolledBack) {
		t.Fatalf("err = %v, want ErrTokenWriteRolledBack", err)
	}
	// File must be renamed back to active-* (not left as flushing-*).
	entries, err := os.ReadDir(filepath.Join(dir, usageSpoolDirName))
	if err != nil || len(entries) != 1 || entries[0].Name() != origBase {
		t.Fatalf("spool entries after rolled-back active recovery = %v (%v), want [%s]", entries, err, origBase)
	}

	// Even after a 30-hour outage (>23h MayBeForgotten), retrying recovers it.
	now = now.Add(30 * time.Hour)
	if err := svc2.RecoverUsageSpool(ctx); err != nil {
		t.Fatalf("recovery after 30h outage failed: %v", err)
	}
	if reqs, _, _ := st.totalRequests(); reqs != 1 {
		t.Fatalf("recovered requests = %d, want 1", reqs)
	}
}
