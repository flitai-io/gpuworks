package auditaccess

import (
	"context"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// BuildRetentionStatus builds a dto.AuditRetentionStatus from auditlog.RetentionInfo.
func BuildRetentionStatus(in auditlog.RetentionInfo) dto.AuditRetentionStatus {
	warnings := make([]dto.AuditRetentionWarning, len(in.Warnings))
	for i, w := range in.Warnings {
		warnings[i] = dto.AuditRetentionWarning(w)
	}
	out := dto.AuditRetentionStatus{
		RetentionDays:  in.RetentionDays,
		MinDays:        in.MinDays,
		MaxDays:        in.MaxDays,
		Rows:           in.Rows,
		LimitRows:      in.LimitRows,
		EstimatedBytes: in.EstimatedBytes,
		Warnings:       warnings,
	}
	if in.OldestAt != nil && *in.OldestAt > 0 {
		t := time.UnixMilli(*in.OldestAt).UTC()
		out.OldestAt = &t
	}
	return out
}

// RetentionOps supplies the optional clock-jump observation and trim trigger
// from the opsstats service.
type RetentionOps interface {
	AuditClockJumpSeconds() int64
	KickAuditRetention()
}

// RetentionStatusSource reads retention info given the observed clock jump.
type RetentionStatusSource interface {
	AuditRetentionStatus(ctx context.Context, clockJumpSeconds int64, now time.Time) (auditlog.RetentionInfo, error)
}

func readRetentionWithOps(ctx context.Context, src RetentionStatusSource, ops RetentionOps) (auditlog.RetentionInfo, error) {
	var jump int64
	if ops != nil {
		jump = ops.AuditClockJumpSeconds()
	}
	return src.AuditRetentionStatus(ctx, jump, time.Time{})
}

// RetentionForOps authorizes a platform admin with audit.read and returns the
// retention status DTO using ops for clock-jump observation.
func RetentionForOps(ctx context.Context, src RetentionStatusSource, ops RetentionOps) (dto.AuditRetentionStatus, error) {
	return Retention(ctx, func(ctx context.Context) (auditlog.RetentionInfo, error) {
		return readRetentionWithOps(ctx, src, ops)
	})
}

// SetRetentionForOps authorizes a platform admin with audit.retention_set,
// updates retention via write, kicks ops on change, and returns the status DTO.
func SetRetentionForOps(ctx context.Context, write func(context.Context) (bool, error), src RetentionStatusSource, ops RetentionOps) (dto.AuditRetentionStatus, error) {
	var kick func()
	if ops != nil {
		kick = ops.KickAuditRetention
	}
	return SetRetention(ctx, write, kick, func(ctx context.Context) (auditlog.RetentionInfo, error) {
		return readRetentionWithOps(ctx, src, ops)
	})
}

// Retention authorizes a platform admin with audit.read and builds the status DTO.
func Retention(ctx context.Context, read func(context.Context) (auditlog.RetentionInfo, error)) (dto.AuditRetentionStatus, error) {
	if err := CheckPlatformCaller(ctx); err != nil {
		return dto.AuditRetentionStatus{}, err
	}
	in, err := read(ctx)
	if err != nil {
		return dto.AuditRetentionStatus{}, err
	}
	return BuildRetentionStatus(in), nil
}

// SetRetention authorizes a platform admin with audit.retention_set, runs
// write, kicks retention on change, and returns the refreshed status DTO.
func SetRetention(
	ctx context.Context,
	write func(context.Context) (changed bool, err error),
	onChange func(),
	read func(context.Context) (auditlog.RetentionInfo, error),
) (dto.AuditRetentionStatus, error) {
	if err := CheckPlatformAction(ctx, auth.ActionAuditRetentionSet, "audit_retention"); err != nil {
		return dto.AuditRetentionStatus{}, err
	}
	changed, err := write(ctx)
	if err != nil {
		return dto.AuditRetentionStatus{}, err
	}
	if changed && onChange != nil {
		onChange()
	}
	in, err := read(ctx)
	if err != nil {
		return dto.AuditRetentionStatus{}, err
	}
	return BuildRetentionStatus(in), nil
}
