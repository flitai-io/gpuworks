package opsstats

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/opsstats/opsmodel"
	"gpuworks.ai/gpuworks/internal/server/rollup"
)

type stubAuditTermStore struct {
	mu           sync.Mutex
	keepsAudit   bool
	calls        int
	skipAgeCalls []bool
	res          func(call int, skipAge bool, onBefore func(rows, limit int64)) opsmodel.AuditTrimResult
}

func (s *stubAuditTermStore) UsageRollupState(time.Time) (UsageRollupState, error) {
	return UsageRollupState{}, nil
}
func (s *stubAuditTermStore) StatsRollupState(context.Context) (StatsRollupState, error) {
	return StatsRollupState{}, nil
}
func (s *stubAuditTermStore) AddUsageBackfill(context.Context, map[rollup.UsageKey]rollup.Usage, int64, bool) error {
	return nil
}
func (s *stubAuditTermStore) AddQualityBackfill(context.Context, map[rollup.QualityKey]rollup.Quality, int64, bool) error {
	return nil
}
func (s *stubAuditTermStore) GPUTimeSnapshot(context.Context) (GPUTimeSnapshot, error) {
	return GPUTimeSnapshot{}, nil
}
func (s *stubAuditTermStore) LastMeteringMinute(context.Context) (int64, error) { return 0, nil }
func (s *stubAuditTermStore) CommitMeteringMinute(context.Context, MeteringMinute) (MeteringCommit, error) {
	return MeteringCommit{}, nil
}
func (s *stubAuditTermStore) StatsRolledDays(context.Context, rollup.Day, rollup.Day) (map[rollup.Day]bool, error) {
	return map[rollup.Day]bool{}, nil
}
func (s *stubAuditTermStore) UsageDayRolled(context.Context, rollup.Day, *time.Location) (bool, error) {
	return true, nil
}
func (s *stubAuditTermStore) RollupUsageDay(context.Context, rollup.Day, *time.Location) error {
	return nil
}
func (s *stubAuditTermStore) StatsDayRolled(context.Context, rollup.Day) (bool, error) {
	return true, nil
}
func (s *stubAuditTermStore) RollupStatsDay(context.Context, rollup.Day, *time.Location) error {
	return nil
}
func (s *stubAuditTermStore) RetainUsage(context.Context, int64, rollup.Day) (int64, error) {
	return 0, nil
}
func (s *stubAuditTermStore) RetainStats(context.Context, int64, rollup.Day) (int64, error) {
	return 0, nil
}

func (s *stubAuditTermStore) KeepsAudit() bool { return s.keepsAudit }

func (s *stubAuditTermStore) TrimAuditEvents(
	_ context.Context,
	_ time.Time,
	skipAge bool,
	_ time.Duration,
	onBeforeSizeTrim func(rows, limitRows int64),
) (opsmodel.AuditTrimResult, error) {
	s.mu.Lock()
	s.calls++
	c := s.calls
	s.skipAgeCalls = append(s.skipAgeCalls, skipAge)
	fn := s.res
	s.mu.Unlock()
	if fn != nil {
		return fn(c, skipAge, onBeforeSizeTrim), nil
	}
	return opsmodel.AuditTrimResult{RetentionDays: 180}, nil
}

func TestAuditClockGuardScenarios(t *testing.T) {
	baseWall := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	baseBoot := 10 * time.Hour

	t.Run("host suspend advances wall and boottime equally (no pause)", func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		g := newAuditClockGuard(baseWall, baseBoot)
		// 6 hours of host suspend: both wall and CLOCK_BOOTTIME advance 6h.
		jump, paused := g.check(baseWall.Add(6*time.Hour), baseBoot+6*time.Hour, log)
		if paused || jump != 0 {
			t.Fatalf("suspend paused=%v jump=%d, want not paused", paused, jump)
		}
	})

	t.Run("clock behind / backward jump does not pause", func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		g := newAuditClockGuard(baseWall, baseBoot)
		jump, paused := g.check(baseWall.Add(-3*time.Hour), baseBoot+10*time.Minute, log)
		if paused || jump != 0 {
			t.Fatalf("backward jump paused=%v jump=%d, want not paused", paused, jump)
		}
	})

	t.Run("forward jump pauses then resumes when corrected back", func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		g := newAuditClockGuard(baseWall, baseBoot)
		jump, paused := g.check(baseWall.Add(3*time.Hour), baseBoot+5*time.Minute, log)
		if !paused || jump <= 3600 {
			t.Fatalf("forward jump paused=%v jump=%d, want paused with >3600s", paused, jump)
		}
		if !strings.Contains(buf.String(), messages.ErrorAuditTrimPaused) {
			t.Errorf("expected AUDIT_TRIM_PAUSED log, got %s", buf.String())
		}
		// Corrected back within 1h.
		jump, paused = g.check(baseWall.Add(15*time.Minute), baseBoot+15*time.Minute, log)
		if paused || jump != 0 {
			t.Fatalf("corrected back paused=%v jump=%d, want resumed", paused, jump)
		}
	})

	t.Run("clock behind at term start then corrected forward pauses and resumes after 24h steady", func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		g := newAuditClockGuard(baseWall, baseBoot)
		// Wall clock jumps +2h ahead of baseline at boot+10m.
		w1, b1 := baseWall.Add(2*time.Hour+10*time.Minute), baseBoot+10*time.Minute
		jump, paused := g.check(w1, b1, log)
		if !paused || jump != 7200 {
			t.Fatalf("initial correction paused=%v jump=%d, want paused 7200", paused, jump)
		}
		// 23h later, steady: still paused.
		jump, paused = g.check(w1.Add(23*time.Hour), b1+23*time.Hour, log)
		if !paused || jump != 7200 {
			t.Fatalf("after 23h paused=%v jump=%d, want still paused", paused, jump)
		}
		// 24h later, steady: rebases and resumes!
		jump, paused = g.check(w1.Add(24*time.Hour), b1+24*time.Hour, log)
		if paused || jump != 0 {
			t.Fatalf("after 24h steady paused=%v jump=%d, want resumed", paused, jump)
		}
		// Subsequent steady tick remains unpaused against new baseline.
		jump, paused = g.check(w1.Add(25*time.Hour), b1+25*time.Hour, log)
		if paused || jump != 0 {
			t.Fatalf("after rebase paused=%v jump=%d, want unpaused", paused, jump)
		}
	})
}

func TestRetainAuditLogsNearLimitBeforeSizeTrimAndContinuesBacklog(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	wall := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	boot := 5 * time.Hour

	rowsBefore, limitRows, oldestAt, lastTrimAt := int64(251), int64(250), wall.Add(-48*time.Hour).UnixMilli(), wall.UnixMilli()
	var order []string
	termStore := &stubAuditTermStore{
		keepsAudit: true,
		res: func(call int, skipAge bool, onBefore func(rows, limit int64)) opsmodel.AuditTrimResult {
			if call == 1 {
				if onBefore != nil {
					onBefore(rowsBefore, limitRows)
				}
				order = append(order, "deleted")
				rem := int64(52)
				return opsmodel.AuditTrimResult{
					SizeDeleted:    200,
					More:           true,
					RetentionDays:  180,
					Rows:           &rem,
					LimitRows:      &limitRows,
					NearLimit:      false,
					OldestAt:       &oldestAt,
					LastSizeTrimAt: &lastTrimAt,
				}
			}
			rem := int64(52)
			return opsmodel.AuditTrimResult{
				RetentionDays: 180,
				Rows:          &rem,
				LimitRows:     &limitRows,
				More:          false,
			}
		},
	}

	svc := &Service{
		log:            log,
		term:           termStore,
		now:            func() time.Time { return wall },
		auditBootClock: func() time.Duration { return boot },
	}
	term := newAuditTrimTerm(wall, boot)

	// Simulate clock jump: skipAge must be true, size trim still runs!
	wall = wall.Add(2 * time.Hour)
	boot += time.Minute
	more := svc.retainAudit(context.Background(), term)
	if !more {
		t.Fatal("first pass returned more=false, want true")
	}
	if got := svc.AuditClockJumpSeconds(); got <= 3600 {
		t.Fatalf("AuditClockJumpSeconds() = %d, want > 3600", got)
	}
	if !termStore.skipAgeCalls[0] {
		t.Fatal("expected skipAge=true when wall clock jumped")
	}
	logs := buf.String()
	nearIdx := strings.Index(logs, messages.ErrorAuditSizeNearLimit)
	earlyIdx := strings.Index(logs, messages.ErrorAuditTrimmedEarly)
	if nearIdx < 0 || earlyIdx < 0 || nearIdx > earlyIdx {
		t.Fatalf("expected AUDIT_SIZE_NEAR_LIMIT logged before AUDIT_TRIMMED_EARLY, got:\n%s", logs)
	}
	if len(order) != 1 || order[0] != "deleted" {
		t.Fatalf("unexpected order: %v", order)
	}

	// Second pass completes backlog.
	more = svc.retainAudit(context.Background(), term)
	if more {
		t.Fatal("second pass returned more=true, want false")
	}
}
