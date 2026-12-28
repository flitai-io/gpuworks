package opsstats

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/replicated"
	"gpuworks.ai/gpuworks/internal/server/rollup"
	"gpuworks.ai/gpuworks/internal/server/uxrecord"
)

func TestUsageRecordEncodeDecodeParityWithRollup(t *testing.T) {
	base := time.Date(2026, 12, 27, 9, 59, 58, 0, time.UTC)
	cases := []struct {
		name string
		rec  uxrecord.Request
	}{
		{
			name: "full usage with cache and reasoning",
			rec: uxrecord.Request{
				ReceivedMS: base.UnixMilli(), EndMS: 5000, // ends in 10:00
				TenantID: 7, APIKeyID: 11, UserID: 23, DeploymentID: 41, Source: uxrecord.SourceAPI,
				Usage: true, PromptTokens: 120, CompletionTokens: 64, ReasoningTokens: 18, CachedTokens: 40,
			},
		},
		{
			name: "usage with zero cache and zero reasoning reported",
			rec: uxrecord.Request{
				ReceivedMS: base.UnixMilli(), EndMS: 500, // ends in 09:00
				TenantID: 1, APIKeyID: 0, UserID: 5, DeploymentID: 9, Source: uxrecord.SourcePlayground,
				Usage: true, PromptTokens: 16, CompletionTokens: 8, ReasoningTokens: 0, CachedTokens: 0,
			},
		},
		{
			name: "usage with unknown cache and reasoning",
			rec: uxrecord.Request{
				ReceivedMS: base.UnixMilli(), EndMS: 100,
				TenantID: 2, APIKeyID: 3, UserID: 4, DeploymentID: 5, Source: uxrecord.SourceBatch,
				Usage: true, PromptTokens: 100, CompletionTokens: 50, ReasoningTokens: uxrecord.Unknown, CachedTokens: uxrecord.Unknown,
			},
		},
		{
			name: "no usage reported",
			rec: uxrecord.Request{
				ReceivedMS: base.UnixMilli(), EndMS: -1,
				TenantID: 3, APIKeyID: 8, UserID: 9, DeploymentID: 12, Source: uxrecord.SourceEvaluation,
				Usage: false, PromptTokens: 999, CompletionTokens: 888, ReasoningTokens: 77, CachedTokens: 66,
			},
		},
		{
			name: "negative prompt and completion clamped to zero",
			rec: uxrecord.Request{
				ReceivedMS: base.UnixMilli(), EndMS: 0,
				TenantID: 0, APIKeyID: 0, UserID: 0, DeploymentID: 1, Source: uxrecord.SourceAPI,
				Usage: true, PromptTokens: -5, CompletionTokens: -2, ReasoningTokens: uxrecord.Unknown, CachedTokens: uxrecord.Unknown,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acc := rollup.NewRequests()
			acc.Observe(tc.rec)
			wantDelta := acc.TakeUsage()

			var buf [usageSpoolRecordSize]byte
			encodeUsageRecord(&buf, tc.rec)
			gotKey, gotUsage, ok := decodeUsageRecord(&buf)
			if !ok {
				t.Fatal("decodeUsageRecord failed on freshly encoded record")
			}
			wantUsage, exists := wantDelta[gotKey]
			if !exists || len(wantDelta) != 1 {
				t.Fatalf("decoded key %+v not matching rollup delta %+v", gotKey, wantDelta)
			}
			if gotUsage != wantUsage {
				t.Fatalf("decoded usage = %+v, want %+v", gotUsage, wantUsage)
			}
		})
	}
}

func TestUsageSpoolTornAndCorruptTailRecoversPrecedingRecords(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)
	rec := uxrecord.Request{
		ReceivedMS: now.UnixMilli(), EndMS: 50,
		TenantID: 2, APIKeyID: 3, UserID: 4, DeploymentID: 5, Source: uxrecord.SourceAPI,
		Usage: true, PromptTokens: 16, CompletionTokens: 8, ReasoningTokens: uxrecord.Unknown, CachedTokens: uxrecord.Unknown,
	}

	for _, tc := range []struct {
		name   string
		append func(t *testing.T, f *os.File)
	}{
		{
			name: "torn partial record at tail",
			append: func(t *testing.T, f *os.File) {
				var partial [17]byte
				partial[0] = usageSpoolRecordTag
				if _, err := f.Write(partial[:]); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "corrupt checksum record at tail",
			append: func(t *testing.T, f *os.File) {
				var bad [usageSpoolRecordSize]byte
				encodeUsageRecord(&bad, rec)
				bad[15] ^= 0xFF
				if _, err := f.Write(bad[:]); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sp, err := openUsageSpool(dir, "w1", slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			for range 5 {
				sp.Append(rec)
			}
			path := sp.activePath
			if err := sp.activeFile.Close(); err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			tc.append(t, f)
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}

			got := map[rollup.UsageKey]rollup.Usage{}
			recs, trailing, err := readUsageSpoolFile(path, got)
			if err != nil {
				t.Fatalf("readUsageSpoolFile: %v", err)
			}
			if recs != 5 || trailing == 0 {
				t.Fatalf("recs=%d trailing=%d, want 5 and >0", recs, trailing)
			}
			var totalReq, totalPrompt int64
			for _, u := range got {
				totalReq += u.Requests
				totalPrompt += u.PromptTokens
			}
			if totalReq != 5 || totalPrompt != 80 {
				t.Fatalf("recovered req=%d prompt=%d, want 5/80", totalReq, totalPrompt)
			}
		})
	}
}

type idempotentFakeStore struct {
	*fakeOpsStore
	writers    map[string]int64
	totals     map[rollup.UsageKey]rollup.Usage
	failNext   error
	commitFail bool
}

func newIdempotentFakeStore(now time.Time) *idempotentFakeStore {
	return &idempotentFakeStore{
		fakeOpsStore: newFakeOpsStore(now),
		writers:      map[string]int64{},
		totals:       map[rollup.UsageKey]rollup.Usage{},
	}
}

func (f *idempotentFakeStore) FlushTokenUsage(_ context.Context, fl TokenFlush) (TokenFlushResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNext != nil && !f.commitFail {
		err := f.failNext
		f.failNext = nil
		return TokenFlushResult{}, err
	}
	lastStamp, found := f.writers[fl.Writer]
	var out TokenFlushResult
	for _, p := range fl.Pending {
		if found && p.Stamp <= lastStamp {
			out.Resolved++
			continue
		}
		for k, u := range p.Delta {
			sum := f.totals[k]
			sum.Add(u)
			f.totals[k] = sum
			out.Rows++
		}
	}
	for k, u := range fl.Delta {
		sum := f.totals[k]
		sum.Add(u)
		f.totals[k] = sum
		out.Rows++
	}
	f.writers[fl.Writer] = fl.Stamp
	f.tokenFlushes = append(f.tokenFlushes, fl)
	if f.failNext != nil && f.commitFail {
		err := f.failNext
		f.failNext = nil
		f.commitFail = false
		return TokenFlushResult{}, err
	}
	return out, nil
}

func (f *idempotentFakeStore) totalRequests() (reqs, prompt, completion int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.totals {
		reqs += u.Requests
		prompt += u.PromptTokens
		completion += u.CompletionTokens
	}
	return reqs, prompt, completion
}

func newSpoolTestService(t *testing.T, dir string, st *idempotentFakeStore, now *time.Time) *Service {
	t.Helper()
	svc, err := New(Config{
		Settings: replicated.NewGroup(slog.New(slog.DiscardHandler)),
		DataDir:  dir,
		Member:   st,
		Tokens:   st,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetClock(func() time.Time { return *now })
	t.Cleanup(func() { _ = svc.Stats().Close() })
	return svc
}

func TestUsageSpoolCrashBeforeFlushAndRetryAfterUnknownOutcome(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)
	st := newIdempotentFakeStore(now)
	ctx := context.Background()

	svc1 := newSpoolTestService(t, dir, st, &now)
	svc1.StartTokenWrites(ctx, func() int64 { return 0 })

	rec := uxrecord.Request{
		ReceivedMS: now.UnixMilli(), EndMS: 20,
		TenantID: 1, APIKeyID: 9, UserID: 2, DeploymentID: 3, Source: uxrecord.SourceAPI,
		Usage: true, PromptTokens: 16, CompletionTokens: 8, ReasoningTokens: uxrecord.Unknown, CachedTokens: uxrecord.Unknown,
	}
	for range 200 {
		svc1.ObserveRequest(rec)
	}
	// Simulate SIGKILL: drop svc1 without FlushUsage/FinalFlush/Close.
	if reqs, _, _ := st.totalRequests(); reqs != 0 {
		t.Fatalf("before crash recovery requests = %d, want 0", reqs)
	}

	// Simulate first recovery attempt committing to DB then failing with
	// unknown outcome before spool files are unlinked.
	now = now.Add(6 * time.Second)
	st.failNext = errors.New("commit outcome unknown: leader lost")
	st.commitFail = true
	svc2 := newSpoolTestService(t, dir, st, &now)
	svc2.StartTokenWrites(ctx, func() int64 { return 0 })

	if reqs, prompt, comp := st.totalRequests(); reqs != 200 || prompt != 3200 || comp != 1600 {
		t.Fatalf("after committed-but-errored recovery = (%d, %d, %d), want (200, 3200, 1600)", reqs, prompt, comp)
	}
	if !svc2.spool.HasPendingRecovery() {
		t.Fatal("expected spool to retain renamed flushing segments after unknown-outcome error")
	}

	// Retry recovery on svc2 (and then simulate another restart svc3) — must
	// deduplicate via LastFlushMS and never double-count.
	now = now.Add(time.Minute)
	if err := svc2.RecoverUsageSpool(ctx); err != nil {
		t.Fatalf("second recovery failed: %v", err)
	}
	if svc2.spool.HasPendingRecovery() {
		t.Fatal("expected spool recovery queue empty after clean retry")
	}
	if reqs, prompt, comp := st.totalRequests(); reqs != 200 || prompt != 3200 || comp != 1600 {
		t.Fatalf("after idempotent retry = (%d, %d, %d), want (200, 3200, 1600)", reqs, prompt, comp)
	}

	// Clean restart leaves spool directory empty and does not recount.
	svc2.Close()
	entries, err := os.ReadDir(filepath.Join(dir, usageSpoolDirName))
	if err != nil {
		t.Fatalf("ReadDir spool: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("leftover spool files after clean close = %d, want 0", len(entries))
	}
	svc3 := newSpoolTestService(t, dir, st, &now)
	svc3.StartTokenWrites(ctx, func() int64 { return 0 })
	if reqs, prompt, comp := st.totalRequests(); reqs != 200 || prompt != 3200 || comp != 1600 {
		t.Fatalf("after clean restart = (%d, %d, %d), want (200, 3200, 1600)", reqs, prompt, comp)
	}
}

func TestUsageSpoolConcurrentObserveAndFlushExactPartition(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)
	st := newIdempotentFakeStore(now)
	ctx := context.Background()

	svc1 := newSpoolTestService(t, dir, st, &now)
	svc1.StartTokenWrites(ctx, func() int64 { return 0 })

	const workers = 8
	const perWorker = 150
	const wantTotal = workers * perWorker

	stopFlush := make(chan struct{})
	var flushWG sync.WaitGroup
	flushWG.Add(1)
	go func() {
		defer flushWG.Done()
		for {
			select {
			case <-stopFlush:
				return
			default:
				_ = svc1.FlushUsage(ctx, false)
				time.Sleep(time.Millisecond)
			}
		}
	}()

	var prodWG sync.WaitGroup
	for w := range workers {
		prodWG.Add(1)
		go func(id int) {
			defer prodWG.Done()
			rec := uxrecord.Request{
				ReceivedMS: now.UnixMilli(), EndMS: 10,
				TenantID: 1, APIKeyID: uint(id + 1), UserID: 1, DeploymentID: uint(id + 1), Source: uxrecord.SourceAPI,
				Usage: true, PromptTokens: 10, CompletionTokens: 5, ReasoningTokens: uxrecord.Unknown, CachedTokens: uxrecord.Unknown,
			}
			for range perWorker {
				svc1.ObserveRequest(rec)
			}
		}(w)
	}
	prodWG.Wait()
	close(stopFlush)
	flushWG.Wait()

	// Do NOT call FinalFlush or Close — crash with whatever remained in the
	// active segment since the last concurrent FlushUsage.
	svc2 := newSpoolTestService(t, dir, st, &now)
	svc2.StartTokenWrites(ctx, func() int64 { return 0 })

	reqs, prompt, comp := st.totalRequests()
	if reqs != wantTotal || prompt != wantTotal*10 || comp != wantTotal*5 {
		t.Fatalf("after concurrent observe+flush+crash+recover = (%d, %d, %d), want (%d, %d, %d)",
			reqs, prompt, comp, wantTotal, wantTotal*10, wantTotal*5)
	}
}

func TestUsageSpoolAppendZeroAllocs(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 27, 10, 5, 0, 0, time.UTC)
	sp, err := openUsageSpool(dir, "w1", slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer sp.Close()
	rec := uxrecord.Request{
		ReceivedMS: now.UnixMilli(), EndMS: 20,
		TenantID: 1, APIKeyID: 3, UserID: 2, DeploymentID: 5, Source: uxrecord.SourceAPI,
		Usage: true, PromptTokens: 16, CompletionTokens: 8, ReasoningTokens: uxrecord.Unknown, CachedTokens: uxrecord.Unknown,
	}
	// Warm up lazy directory + file creation.
	sp.Append(rec)
	allocs := testing.AllocsPerRun(100, func() {
		sp.Append(rec)
	})
	if allocs != 0 {
		t.Fatalf("usageSpool.Append allocated %.2f times/op, want 0", allocs)
	}
}
