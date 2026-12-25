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
		return 0, notAllowed()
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
		return notAllowed()
	}
	return nil
}

func notAllowed() error {
	return messages.NewProductError(messages.ErrorActionNotAllowed, "this action is not allowed to the caller",
		map[string]any{"action": auth.ActionAuditRead.Name()})
}
