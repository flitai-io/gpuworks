package opsstats

import (
	"context"
	"log/slog"
	"time"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/opsstats/opsmodel"
)

const (
	// auditClockJumpThreshold is how far ahead of CLOCK_BOOTTIME the wall
	// clock may move before age-based audit trimming pauses (ADR 0104
	// decision 6).
	auditClockJumpThreshold = time.Hour
	// auditClockSteadyWindow is how long the clock must stay steady before a
	// paused leader rebases and resumes age-based trimming.
	auditClockSteadyWindow = 24 * time.Hour
	// auditTrimDefaultBudget bounds one audit trim pass inside
	// RunUsageMaintenance so roll-ups and flushes are never starved by a large
	// backlog (ADR 0104 revision 3).
	auditTrimDefaultBudget = 10 * time.Second
	auditMillisPerDay      = int64(24 * time.Hour / time.Millisecond)
)

// AuditTrimStore is optionally implemented by TermStore when the store keeps
// audit events.
type AuditTrimStore interface {
	KeepsAudit() bool
	TrimAuditEvents(
		ctx context.Context,
		now time.Time,
		skipAge bool,
		budget time.Duration,
		onBeforeSizeTrim func(rows, limitRows int64),
	) (opsmodel.AuditTrimResult, error)
}

// auditClockGuard detects forward wall-clock jumps against boot time within
// one leadership term (ADR 0104 decision 6).
type auditClockGuard struct {
	baseWall   time.Time
	baseBoot   time.Duration
	paused     bool
	steadyWall time.Time
	steadyBoot time.Duration
}

func newAuditClockGuard(wall time.Time, boot time.Duration) auditClockGuard {
	return auditClockGuard{baseWall: wall, baseBoot: boot}
}

// check evaluates wall vs boot elapsed time since the term's baseline. It
// returns the positive forward jump in seconds and whether age trimming is
// currently paused.
func (g *auditClockGuard) check(wall time.Time, boot time.Duration, log *slog.Logger) (int64, bool) {
	drift := wall.Sub(g.baseWall) - (boot - g.baseBoot)
	if drift <= auditClockJumpThreshold {
		if g.paused {
			g.paused = false
			log.Info("age-based audit trimming resumed: wall clock is back within threshold")
		}
		return 0, false
	}
	jumpSeconds := int64(drift / time.Second)
	if !g.paused {
		g.paused = true
		g.steadyWall = wall
		g.steadyBoot = boot
		log.Warn("age-based audit trimming paused: wall clock jumped ahead of boot time",
			"code", messages.ErrorAuditTrimPaused, "clock_jump_seconds", jumpSeconds)
		return jumpSeconds, true
	}
	steadyDrift := wall.Sub(g.steadyWall) - (boot - g.steadyBoot)
	if steadyDrift > auditClockJumpThreshold || steadyDrift < -auditClockJumpThreshold {
		g.steadyWall = wall
		g.steadyBoot = boot
		return jumpSeconds, true
	}
	if boot-g.steadyBoot >= auditClockSteadyWindow {
		g.baseWall = wall
		g.baseBoot = boot
		g.paused = false
		log.Info("age-based audit trimming resumed with new clock baseline after 24h steady clock")
		return 0, false
	}
	return jumpSeconds, true
}

// auditTrimTerm holds per-leadership-term state for audit trimming and warning
// deduplication.
type auditTrimTerm struct {
	clock           auditClockGuard
	warnedNearLimit bool
}

func newAuditTrimTerm(wall time.Time, boot time.Duration) *auditTrimTerm {
	return &auditTrimTerm{clock: newAuditClockGuard(wall, boot)}
}

func (s *Service) bootTime() time.Duration {
	if s.auditBootClock != nil {
		return s.auditBootClock()
	}
	return defaultBootClock()
}

func (s *Service) auditTrimBudget() time.Duration {
	if s.auditTrimPassBudget > 0 {
		return s.auditTrimPassBudget
	}
	return auditTrimDefaultBudget
}

// AuditClockJumpSeconds returns the current forward clock jump (in seconds)
// pausing age-based audit trimming on the active leader, or 0 when not paused.
func (s *Service) AuditClockJumpSeconds() int64 {
	if s == nil {
		return 0
	}
	return s.auditClockJump.Load()
}

// KickAuditRetention triggers an immediate leader maintenance pass after the
// audit retention days setting changes.
func (s *Service) KickAuditRetention() {
	if s == nil || s.usageKick == nil {
		return
	}
	select {
	case s.usageKick <- struct{}{}:
	default:
	}
}

// SetAuditBootClock overrides the boot-time clock used by the audit clock-jump
// guard in tests.
func (s *Service) SetAuditBootClock(fn func() time.Duration) { s.auditBootClock = fn }

// SetAuditTrimPassBudget overrides the per-pass time budget for audit trimming
// in tests.
func (s *Service) SetAuditTrimPassBudget(d time.Duration) { s.auditTrimPassBudget = d }

// retainAudit runs one bounded audit retention pass on the leader and returns
// true when more rows remain to be trimmed on the next pass.
func (s *Service) retainAudit(ctx context.Context, term *auditTrimTerm) bool {
	trimmer, ok := s.term.(AuditTrimStore)
	if !ok || !trimmer.KeepsAudit() || ctx.Err() != nil {
		s.auditClockJump.Store(0)
		return false
	}
	wall := s.now()
	boot := s.bootTime()
	jumpSeconds, paused := term.clock.check(wall, boot, s.log)
	s.auditClockJump.Store(jumpSeconds)

	onBeforeSizeTrim := func(rows, limitRows int64) {
		if !term.warnedNearLimit {
			term.warnedNearLimit = true
			s.log.Warn("audit log reached warning threshold before size trim",
				"code", messages.ErrorAuditSizeNearLimit, "rows", rows, "limit_rows", limitRows)
		}
	}

	res, err := trimmer.TrimAuditEvents(ctx, wall, paused, s.auditTrimBudget(), onBeforeSizeTrim)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("audit event retention pass failed", "err", err)
		}
		return false
	}
	if res.NearLimit {
		if !term.warnedNearLimit && res.Rows != nil && res.LimitRows != nil {
			term.warnedNearLimit = true
			s.log.Warn("audit log is approaching its row limit",
				"code", messages.ErrorAuditSizeNearLimit, "rows", *res.Rows, "limit_rows", *res.LimitRows)
		}
	} else {
		term.warnedNearLimit = false
	}
	if res.SizeDeleted > 0 {
		nowMS := wall.UnixMilli()
		var keptDays int64
		if res.OldestAt != nil && nowMS > *res.OldestAt {
			keptDays = (nowMS - *res.OldestAt) / auditMillisPerDay
		}
		var lastTrimAt int64
		if res.LastSizeTrimAt != nil {
			lastTrimAt = *res.LastSizeTrimAt
		}
		s.log.Warn("audit events trimmed early due to row limit",
			"code", messages.ErrorAuditTrimmedEarly,
			"retention_days", res.RetentionDays,
			"kept_days", keptDays,
			"last_trim_at", lastTrimAt,
			"deleted", res.SizeDeleted)
	}
	return res.More
}
