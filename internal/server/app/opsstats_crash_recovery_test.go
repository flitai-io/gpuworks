package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/analytics"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/opsstats"
	"gpuworks.ai/gpuworks/internal/server/replicated"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/uxrecord"
)

// Run with:
//
//	go test -tags tenantguard -race -run 'TestUsageCrashRecovery' ./internal/server/app/

func openTestOpsStatsAt(t *testing.T, dir string, st *store.Store, now *time.Time) *opsstats.Service {
	t.Helper()
	repo := st.OpsStatsRepo()
	ops, err := opsstats.New(opsstats.Config{
		Settings:         replicated.NewGroup(slog.New(slog.DiscardHandler)),
		DataDir:          dir,
		MetricsRetention: 72 * time.Hour,
		Member:           repo,
		Term:             repo,
		Tokens:           repo,
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	ops.SetClock(func() time.Time { return *now })
	t.Cleanup(func() { _ = ops.Stats().Close() })
	return ops
}

func queryAnalyticsUsage(t *testing.T, st *store.Store, ops *opsstats.Service, from, to time.Time) (int64, int64, int64, int64, int64) {
	t.Helper()
	svc := &analytics.Service{
		Store:       st,
		Stats:       ops.Stats(),
		Retention:   func() store.DataRetention { return store.DataRetentionFromOpsStats(ops.Retention()) },
		LiveSinceMS: ops.LiveSinceMS(),
		Now:         ops.Now,
	}
	out, err := svc.Usage(context.Background(), analytics.Query{
		FromMS:      from.UnixMilli(),
		ToMS:        to.UnixMilli(),
		Granularity: "hour",
	}, analytics.UsageFilter{})
	if err != nil {
		t.Fatalf("analytics.Usage: %v", err)
	}
	return out.Totals.Requests, out.Totals.PromptTokens, out.Totals.CompletionTokens, out.Totals.CachedTokens, out.Totals.ReasoningTokens
}

func testUsageRec(at time.Time, dep, key uint, prompt, comp, cached, reasoning int32) uxrecord.Request {
	return uxrecord.Request{
		ReceivedMS: at.Add(-20 * time.Millisecond).UnixMilli(), EndMS: 20,
		TenantID: uint(store.DefaultTenantID), DeploymentID: dep, APIKeyID: key, UserID: 1, Source: uxrecord.SourceAPI,
		Stream: false, Status: 200, Outcome: uxrecord.OutcomeOK, FinishReason: "stop",
		FirstThinkMS: uxrecord.Unknown, FirstAnswerMS: uxrecord.Unknown, LastChunkMS: uxrecord.Unknown,
		Usage: true, PromptTokens: prompt, CompletionTokens: comp, CachedTokens: cached, ReasoningTokens: reasoning,
	}
}

// Regression for GWKS-1276: 200 completed requests before an ungraceful crash
// (no FlushUsage / FinalFlush / Close) must be reconciled in analytics/usage
// immediately upon restart, and subsequent flushes or clean restarts must
// never double-count them.
func TestUsageCrashRecoveryReconcilesAnalyticsAfterUngracefulStop(t *testing.T) {
	dir := t.TempDir()
	st := telemetryTestStore(t)
	now := time.Date(2026, 12, 27, 13, 47, 0, 0, time.UTC)
	from := now.Truncate(time.Hour)
	to := from.Add(time.Hour)
	ctx := context.Background()

	// Process 1: establish baseline (10 flushed requests).
	ops1 := openTestOpsStatsAt(t, dir, st, &now)
	ops1.StartTokenWrites(ctx, func() int64 { return 0 })
	for range 10 {
		ops1.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, uxrecord.Unknown, uxrecord.Unknown))
	}
	if err := ops1.FlushUsage(ctx, false); err != nil {
		t.Fatal(err)
	}
	reqs, prompt, comp, _, _ := queryAnalyticsUsage(t, st, ops1, from, to)
	if reqs != 10 || prompt != 160 || comp != 80 {
		t.Fatalf("baseline usage = (%d, %d, %d), want (10, 160, 80)", reqs, prompt, comp)
	}

	// Send 200 successful requests, then simulate SIGKILL: no FlushUsage, no
	// FinalFlush, no Close.
	now = now.Add(5 * time.Second)
	for range 200 {
		ops1.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, 4, 2))
	}
	reqs, prompt, comp, _, _ = queryAnalyticsUsage(t, st, ops1, from, to)
	if reqs != 10 || prompt != 160 || comp != 80 {
		t.Fatalf("before restart DB should still hold only baseline (10, 160, 80), got (%d, %d, %d)", reqs, prompt, comp)
	}

	// Process 2 starts on the same data directory and main DB 6s later.
	now = now.Add(6 * time.Second)
	ops2 := openTestOpsStatsAt(t, dir, st, &now)
	ops2.StartTokenWrites(ctx, func() int64 { return 0 })

	reqs, prompt, comp, cached, reasoning := queryAnalyticsUsage(t, st, ops2, from, to)
	if reqs != 210 || prompt != 3360 || comp != 1680 || cached != 800 || reasoning != 400 {
		t.Fatalf("post-crash analytics/usage = (req=%d, prompt=%d, comp=%d, cached=%d, reasoning=%d), want (210, 3360, 1680, 800, 400)",
			reqs, prompt, comp, cached, reasoning)
	}

	// Wait past a minute flush, add 1 probe request, flush, cleanly close, and
	// restart a third process: total must be exactly 211 (no duplicate count).
	now = now.Add(time.Minute)
	ops2.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, uxrecord.Unknown, uxrecord.Unknown))
	if err := ops2.FlushUsage(ctx, false); err != nil {
		t.Fatal(err)
	}
	ops2.Close()

	now = now.Add(10 * time.Second)
	ops3 := openTestOpsStatsAt(t, dir, st, &now)
	ops3.StartTokenWrites(ctx, func() int64 { return 0 })
	if err := ops3.FlushUsage(ctx, false); err != nil {
		t.Fatal(err)
	}
	reqs, prompt, comp, cached, reasoning = queryAnalyticsUsage(t, st, ops3, from, to)
	if reqs != 211 || prompt != 3376 || comp != 1688 || cached != 800 || reasoning != 400 {
		t.Fatalf("after clean restart analytics/usage = (req=%d, prompt=%d, comp=%d, cached=%d, reasoning=%d), want (211, 3376, 1688, 800, 400)",
			reqs, prompt, comp, cached, reasoning)
	}
}

// Crash points around FlushUsage:
//   - crash AFTER DB commit before spool file unlink (unknown outcome) -> no duplicate;
//   - crash BEFORE DB commit after sealing -> applied exactly once;
//   - crash AFTER ErrTokenWriteRolledBack + new requests -> both applied once;
//   - crash AFTER FlushReplicatedStats resolved pending usage -> no duplicate.
func TestUsageCrashRecoveryHandlesInFlightCommitAndRollbackWithoutDuplicates(t *testing.T) {
	ctx := context.Background()

	t.Run("crash after DB commit before spool delete deduplicates via writer stamp", func(t *testing.T) {
		dir := t.TempDir()
		st := telemetryTestStore(t)
		now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)

		ops1 := openTestOpsStatsAt(t, dir, st, &now)
		ops1.StartTokenWrites(ctx, func() int64 { return 0 })
		realWrite, _ := ops1.TokenWriters()
		ops1.SetTokenWriters(func(ctx context.Context, f opsstats.TokenFlush) (opsstats.TokenFlushResult, error) {
			if _, err := realWrite(ctx, f); err != nil {
				t.Fatal(err)
			}
			// Simulate process killed / connection lost after DB committed
			// so spool keeps flushing-<W1>-<stamp>-* on disk.
			return opsstats.TokenFlushResult{}, errors.New("commit outcome unknown: leader lost")
		}, nil)

		now = now.Add(time.Minute)
		for range 7 {
			ops1.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, uxrecord.Unknown, uxrecord.Unknown))
		}
		if err := ops1.FlushUsage(ctx, false); err == nil {
			t.Fatal("expected injected unknown-outcome error")
		}
		if got := tokenRequests(t, st); got != 7 {
			t.Fatalf("DB requests after committed flush = %d, want 7", got)
		}

		// Restart on same dir+DB: recovery reads flushing-<W1>-<stamp>-* and
		// FlushTokenUsage sees p.Stamp <= row.LastFlushMS -> skips without duplicating.
		now = now.Add(10 * time.Second)
		ops2 := openTestOpsStatsAt(t, dir, st, &now)
		ops2.StartTokenWrites(ctx, func() int64 { return 0 })
		if got := tokenRequests(t, st); got != 7 {
			t.Fatalf("DB requests after crash recovery = %d, want 7 (no duplicate)", got)
		}
	})

	t.Run("crash after rollback and subsequent requests recovers both once", func(t *testing.T) {
		dir := t.TempDir()
		st := telemetryTestStore(t)
		now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)

		ops1 := openTestOpsStatsAt(t, dir, st, &now)
		ops1.StartTokenWrites(ctx, func() int64 { return 0 })
		ops1.SetTokenWriters(func(context.Context, opsstats.TokenFlush) (opsstats.TokenFlushResult, error) {
			return opsstats.TokenFlushResult{}, fmt.Errorf("%w: database is locked", opsstats.ErrTokenWriteRolledBack)
		}, nil)

		for range 5 {
			ops1.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, uxrecord.Unknown, uxrecord.Unknown))
		}
		if err := ops1.FlushUsage(ctx, false); !errors.Is(err, opsstats.ErrTokenWriteRolledBack) {
			t.Fatalf("flush err = %v, want ErrTokenWriteRolledBack", err)
		}
		// 3 more requests arrive after rollback, then SIGKILL.
		for range 3 {
			ops1.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, uxrecord.Unknown, uxrecord.Unknown))
		}

		now = now.Add(10 * time.Second)
		ops2 := openTestOpsStatsAt(t, dir, st, &now)
		ops2.StartTokenWrites(ctx, func() int64 { return 0 })
		if got := tokenRequests(t, st); got != 8 {
			t.Fatalf("DB requests after rollback+crash recovery = %d, want 8", got)
		}
	})

	t.Run("FlushReplicatedStats clears pending spool files once resolved", func(t *testing.T) {
		dir := t.TempDir()
		st := telemetryTestStore(t)
		now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)

		ops1 := openTestOpsStatsAt(t, dir, st, &now)
		ops1.StartTokenWrites(ctx, func() int64 { return 0 })
		realWrite, _ := ops1.TokenWriters()
		ops1.SetTokenWriters(func(ctx context.Context, f opsstats.TokenFlush) (opsstats.TokenFlushResult, error) {
			return opsstats.TokenFlushResult{}, errors.New("commit outcome unknown")
		}, nil)

		for range 4 {
			ops1.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, uxrecord.Unknown, uxrecord.Unknown))
		}
		if err := ops1.FlushUsage(ctx, false); err == nil {
			t.Fatal("expected error")
		}
		ops1.SetTokenWriters(realWrite, nil)
		now = now.Add(time.Minute)
		// FlushReplicatedStats resolves w.pending and must remove pendingFiles.
		if err := ops1.FlushReplicatedStats(ctx, false, false); err != nil {
			t.Fatal(err)
		}
		if got := tokenRequests(t, st); got != 4 {
			t.Fatalf("DB requests after FlushReplicatedStats = %d, want 4", got)
		}
		entries, err := os.ReadDir(filepath.Join(dir, "usage-spool"))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected 0 leftover spool files after FlushReplicatedStats resolved pending, got %d", len(entries))
		}
	})
}

// Crash recovery must respect ADR 0103 invariants:
//   - closed metering periods are never modified (recovered rows move to the
//     first open hour and increment LateRows);
//   - clock step-back between registration and crash never drops unsealed
//     active records.
func TestUsageCrashRecoveryRespectsClosedPeriodAndClockStepBack(t *testing.T) {
	ctx := context.Background()

	t.Run("closed period moves recovered rows to first open hour", func(t *testing.T) {
		dir := t.TempDir()
		st := telemetryTestStore(t)
		now := time.Date(2026, 12, 27, 10, 55, 0, 0, time.UTC)

		ops1 := openTestOpsStatsAt(t, dir, st, &now)
		ops1.StartTokenWrites(ctx, func() int64 { return 0 })
		for range 6 {
			ops1.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, uxrecord.Unknown, uxrecord.Unknown))
		}
		// While ops1 is crashed, close hour 10:00.
		closedAt := now.Add(10 * time.Minute).UnixMilli()
		if err := st.DB().Exec(`DELETE FROM metering_periods`).Error; err != nil {
			t.Fatal(err)
		}
		if err := st.DB().Create(&store.MeteringPeriod{HourMS: now.Truncate(time.Hour).Add(-time.Hour).UnixMilli()}).Error; err != nil {
			t.Fatal(err)
		}
		if err := st.DB().Create(&store.MeteringPeriod{HourMS: now.Truncate(time.Hour).UnixMilli(), ClosedAtMS: &closedAt}).Error; err != nil {
			t.Fatal(err)
		}

		now = now.Add(15 * time.Minute) // 11:10
		ops2 := openTestOpsStatsAt(t, dir, st, &now)
		ops2.StartTokenWrites(ctx, func() int64 { return 0 })

		rows := usageRows(t, st)
		wantHour := now.Truncate(time.Hour).UnixMilli()
		if len(rows) != 1 || rows[0].HourMS != wantHour || rows[0].Requests != 6 {
			t.Fatalf("rows = %+v, want 1 row with 6 requests in open hour %d", rows, wantHour)
		}
		if late := ops2.Passes().LateRows; late != 1 {
			t.Fatalf("LateRows = %d, want 1", late)
		}
	})

	t.Run("clock step-back does not drop unsealed active records", func(t *testing.T) {
		dir := t.TempDir()
		st := telemetryTestStore(t)
		now := time.Date(2026, 12, 27, 10, 15, 0, 0, time.UTC)

		ops1 := openTestOpsStatsAt(t, dir, st, &now)
		ops1.StartTokenWrites(ctx, func() int64 { return 0 })

		// Clock steps back 10 minutes before requests arrive and process crashes.
		now = now.Add(-10 * time.Minute)
		for range 9 {
			ops1.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, uxrecord.Unknown, uxrecord.Unknown))
		}

		now = now.Add(5 * time.Second)
		ops2 := openTestOpsStatsAt(t, dir, st, &now)
		ops2.StartTokenWrites(ctx, func() int64 { return 0 })
		if got := tokenRequests(t, st); got != 9 {
			t.Fatalf("DB requests after clock step-back + crash = %d, want 9", got)
		}
	})
}

// End-to-end real OS SIGKILL (kill -9) test: a child process writes 200
// finished requests via opsstats.Service.ObserveRequest and is killed with
// SIGKILL immediately without Close/FinalFlush; the parent reopens the same
// data directory and SQLite DB and verifies exact reconciliation in
// analytics/usage.
func TestUsageCrashRecoveryRealSIGKILLSubprocess(t *testing.T) {
	if os.Getenv("GWKS_TEST_SIGKILL_CHILD") == "1" {
		runSIGKILLUsageChild(t)
		return
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "gpuworks.db")
	now := time.Date(2026, 12, 27, 13, 47, 0, 0, time.UTC)
	from := now.Truncate(time.Hour)
	to := from.Add(time.Hour)

	// Pre-create DB with baseline of 5 flushed requests.
	st, err := store.Open(dbPath, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	ops0 := openTestOpsStatsAt(t, dir, st, &now)
	ops0.StartTokenWrites(context.Background(), func() int64 { return 0 })
	for range 5 {
		ops0.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, uxrecord.Unknown, uxrecord.Unknown))
	}
	ops0.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// Launch child subprocess that observes 200 requests, signals readiness,
	// and blocks so parent sends real SIGKILL (kill -9).
	readyFile := filepath.Join(dir, "child-ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestUsageCrashRecoveryRealSIGKILLSubprocess$")
	cmd.Env = append(os.Environ(),
		"GWKS_TEST_SIGKILL_CHILD=1",
		"GWKS_TEST_SIGKILL_DIR="+dir,
		"GWKS_TEST_SIGKILL_DB="+dbPath,
		"GWKS_TEST_SIGKILL_READY="+readyFile,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatal("timed out waiting for child process to observe 200 requests")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Real SIGKILL immediately after the 200th request completed!
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("SIGKILL child: %v", err)
	}
	_ = cmd.Wait()

	// Reopen DB and opsstats on the same DataDir (simulating systemd restart).
	st2, err := store.Open(dbPath, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	now = now.Add(6 * time.Second)
	ops2 := openTestOpsStatsAt(t, dir, st2, &now)
	ops2.StartTokenWrites(context.Background(), func() int64 { return 0 })

	reqs, prompt, comp, _, _ := queryAnalyticsUsage(t, st2, ops2, from, to)
	if reqs != 205 || prompt != 3280 || comp != 1640 {
		t.Fatalf("after real SIGKILL + restart analytics/usage = (%d, %d, %d), want (205, 3280, 1640)",
			reqs, prompt, comp)
	}
}

func runSIGKILLUsageChild(t *testing.T) {
	dir := os.Getenv("GWKS_TEST_SIGKILL_DIR")
	dbPath := os.Getenv("GWKS_TEST_SIGKILL_DB")
	readyFile := os.Getenv("GWKS_TEST_SIGKILL_READY")
	st, err := store.Open(dbPath, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 13, 47, 5, 0, time.UTC)
	ops := openTestOpsStatsAt(t, dir, st, &now)
	ops.StartTokenWrites(context.Background(), func() int64 { return 0 })
	for range 200 {
		ops.ObserveRequest(testUsageRec(now, 17, 3, 16, 8, uxrecord.Unknown, uxrecord.Unknown))
	}
	if err := os.WriteFile(readyFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Block indefinitely until parent sends SIGKILL.
	select {}
}
