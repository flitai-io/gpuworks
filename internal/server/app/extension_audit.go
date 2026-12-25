package app

import (
	"context"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auditaccess"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// AuditEvents is a page of the audit events of the tenant of the request ctx is
// serving, also for a platform administrator, newest first, with the cursor of
// the next page, empty on the last (auditaccess.Reader.Tenant; ADR 0104
// decision 7). A limit of 0 is 50 events, and 200 is the most.
//
// The caller needs audit.read, whatever the module's route asked for: without
// it the read is refused with ACTION_NOT_ALLOWED, and without a caller (a
// module's own goroutine) with HOST_READ_CALLER_REQUIRED. A server that keeps no
// audit events answers AUDIT_NOT_ENABLED. A storage that fails or takes over
// 5 seconds is a retryable refusal; answer errors with api.WriteReadError, which
// keeps it a 503.
//
// An event of a tenant names whoever acted in it, a platform administrator
// included, with address and credential reference.
func (h *Host) AuditEvents(ctx context.Context, f auditaccess.TenantFilter, cursor string, limit int) ([]dto.AuditEvent, string, error) {
	tenant, err := auditaccess.CallerTenant(ctx)
	if err != nil {
		return nil, "", err
	}
	return h.reg.audit.Tenant(ctx, tenant, f, cursor, limit)
}

// QueryAuditEventsPlatform is AuditEvents over all tenants, or over the one f
// names, for a platform administrator; anyone else is refused with
// ACTION_NOT_ALLOWED. Its events also have their tenant and the proxy's
// address. An action or object filter needs a tenant.
func (h *Host) QueryAuditEventsPlatform(ctx context.Context, f auditaccess.PlatformFilter, cursor string, limit int) ([]dto.PlatformAuditEvent, string, error) {
	if err := auditaccess.CheckPlatformCaller(ctx); err != nil {
		return nil, "", err
	}
	return h.reg.audit.Platform(ctx, f, cursor, limit)
}

// AuditStorage is whether this server keeps audit events and what their storage
// can do, so that a page offers only what works. It holds no event and asks for
// no caller.
func (h *Host) AuditStorage() auditaccess.StorageInfo {
	events, err := h.st.AuditReader()
	if err != nil {
		return auditaccess.StorageInfo{}
	}
	return auditaccess.StorageInfo{Kept: true, Capabilities: events.Capabilities()}
}

// AuditVocabulary is every action, object kind, result and actor kind a core
// audit event can have, the same on every server of this build.
func (h *Host) AuditVocabulary() dto.AuditVocabulary {
	return auditaccess.Vocabulary(api.AuditRouteActions(), store.AuditObjectKinds())
}
