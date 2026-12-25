package app

import (
	"context"
	"io"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auditaccess"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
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

// ModuleAudit builds the audit context of action ("<module>.<verb>") for
// Tables().WriteAudited (ADR 0104 decision 5). The module never states the
// actor: in a signed-in request it is the caller (with OnBehalfOf set to the
// module unless an agent already acts for the user), and without one it is the
// module in the default tenant. A compiled module may name any existing tenant
// on its ModuleObject and answers itself for who may cause the event; never
// place secrets in object IDs or names.
func (h *Host) ModuleAudit(ctx context.Context, action string) store.ModuleAudit {
	return api.ModuleAudit(ctx, h.name, action)
}

// AppendAudit records one event of this module outside a main-database
// transaction (ADR 0104 decision 5), in one attempt of at most 2 seconds.
// Action and object-kind prefixes and named tenant existence are checked
// whether audit is enabled or not. An error returned after validation means
// the event was lost and counted; the module must not undo its work for it.
// On a public route, events a module writes itself are not rate-limited by the
// core; never place secrets in object IDs or names.
func (h *Host) AppendAudit(ctx context.Context, e store.ModuleEvent) error {
	return h.st.AppendModuleAudit(ctx, h.ModuleAudit(ctx, e.Action), e)
}

// AuditEventsAcrossTenants reads up to limit events across all tenants in
// ascending id order after afterID with chain columns (ADR 0104 decision 7).
func (h *Host) AuditEventsAcrossTenants(ctx context.Context, afterID uint64, limit int) ([]dto.ChainedAuditEvent, error) {
	rows, err := h.st.ReadAuditChainAfter(ctx, afterID, limit)
	if err != nil {
		return nil, err
	}
	return auditaccess.ChainRowsToDTO(rows), nil
}

// ExportAuditEvents streams audit events in NDJSON or CSV to w, enforcing
// caller scope and recording an audit.read self-audit event (ADR 0104).
func (h *Host) ExportAuditEvents(ctx context.Context, f auditaccess.ExportFilter, format auditaccess.ExportFormat, w io.Writer) error {
	started, err := auditaccess.Export(ctx, h.st, f, format, w, time.Time{})
	if started {
		result, code := store.AuditResultOK, ""
		if err != nil {
			result, code = store.AuditResultFailed, messages.ErrorInternal
		}
		_ = h.st.AppendAudit(ctx, api.RequestAudit(ctx, auth.ActionAuditRead.Name()), store.AuditObject{}, result, code)
	}
	return err
}

// VerifyAuditChain checks up to limit rows of the hash chain on the read pool
// for a platform admin with audit.verify, recording an audit.verify event.
func (h *Host) VerifyAuditChain(ctx context.Context, cursor string, limit int) (dto.AuditVerifyResult, error) {
	res, startID, broken, err := auditaccess.Verify(ctx, cursor, limit, store.AuditVerifyMaxRows, h.st.VerifyAuditChainPage)
	if err != nil {
		return res, err
	}
	result, code := store.AuditResultOK, ""
	if broken {
		result, code = store.AuditResultFailed, messages.ErrorAuditChainBroken
	}
	_ = h.st.AppendAudit(ctx, api.RequestAudit(ctx, auth.ActionAuditVerify.Name()), store.AuditEventObject(startID), result, code)
	return res, nil
}

// AuditRetention returns audit retention settings, usage estimate and warnings.
func (h *Host) AuditRetention(ctx context.Context) (dto.AuditRetentionStatus, error) {
	return auditaccess.Retention(ctx, h.readAuditRetention)
}

// SetAuditRetention updates audit retention days in the same tx as
// audit.retention_set and kicks leader trimming when changed.
func (h *Host) SetAuditRetention(ctx context.Context, days int) (dto.AuditRetentionStatus, error) {
	write := func(ctx context.Context) (bool, error) {
		_, _, changed, err := h.st.SetAuditRetentionDays(ctx, api.RequestAudit(ctx, auth.ActionAuditRetentionSet.Name()), days)
		return changed, err
	}
	return auditaccess.SetRetention(ctx, write, func() {
		if h.app != nil && h.app.ops != nil {
			h.app.ops.KickAuditRetention()
		}
	}, h.readAuditRetention)
}

func (h *Host) readAuditRetention(ctx context.Context) (auditlog.RetentionInfo, error) {
	var jump int64
	if h.app != nil && h.app.ops != nil {
		jump = h.app.ops.AuditClockJumpSeconds()
	}
	return h.st.AuditRetentionStatus(ctx, jump, time.Time{})
}
