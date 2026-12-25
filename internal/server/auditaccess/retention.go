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
