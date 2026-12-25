package auditaccess

import (
	"context"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// CallerTenant is the tenant whose audit events the caller of the request ctx
// is serving may read: its own, also for a platform administrator. Without a
// caller the answer is HOST_READ_CALLER_REQUIRED, and without audit.read
// ACTION_NOT_ALLOWED.
func CallerTenant(ctx context.Context) (uint, error) {
	claims, ok := auth.ClaimsFrom(ctx)
	switch {
	case !ok:
		return 0, messages.NewProductError(messages.ErrorHostReadCallerRequired,
			"the read is bounded by the caller of the request it serves; this context carries none", map[string]any{"read": "audit_events"})
	case !claims.May(auth.ActionAuditRead):
		return 0, notAllowed(auth.ActionAuditRead)
	case claims.TenantID == 0:
		return auth.DefaultTenantID, nil
	}
	return claims.TenantID, nil
}

// CheckPlatformCaller refuses, as CallerTenant does, a caller that may not read
// the audit events of all tenants: anyone but a platform administrator.
func CheckPlatformCaller(ctx context.Context) error {
	if _, err := CallerTenant(ctx); err != nil {
		return err
	}
	if claims, _ := auth.ClaimsFrom(ctx); !claims.PlatformAdministrator() {
		return notAllowed(auth.ActionAuditRead)
	}
	return nil
}

// CallerInfo returns the caller's tenant and whether the caller is a platform
// administrator, requiring auth.ActionAuditRead.
func CallerInfo(ctx context.Context) (tenant uint, platformAdmin bool, err error) {
	tenant, err = CallerTenant(ctx)
	if err != nil {
		return 0, false, err
	}
	claims, _ := auth.ClaimsFrom(ctx)
	return tenant, claims.PlatformAdministrator(), nil
}

// CheckPlatformAction checks that ctx carries a signed-in platform
// administrator who holds act; without a caller it returns
// HOST_READ_CALLER_REQUIRED, otherwise ACTION_NOT_ALLOWED with act.
func CheckPlatformAction(ctx context.Context, act auth.Action, read string) error {
	claims, ok := auth.ClaimsFrom(ctx)
	switch {
	case !ok:
		return messages.NewProductError(messages.ErrorHostReadCallerRequired,
			"this operation requires a signed-in caller; this context carries none", map[string]any{"read": read})
	case !claims.PlatformAdministrator() || !claims.May(act):
		return notAllowed(act)
	}
	return nil
}

func notAllowed(act auth.Action) error {
	return messages.NewProductError(messages.ErrorActionNotAllowed, "this action is not allowed to the caller",
		map[string]any{"action": act.Name()})
}
