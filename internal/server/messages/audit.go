package messages

import "time"

// ErrorAuditRequired refuses to open a database that keeps audit events
// (the core marker "audit" at version 1 or above) with a build that does not
// record them: its writes would be missing from the record (ADR 0104
// decision 1). Params: marker, stored_version.
const ErrorAuditRequired = "AUDIT_REQUIRED"

// ErrorAuditNotEnabled answers what needs the audit events on a build that
// keeps none.
const ErrorAuditNotEnabled = "AUDIT_NOT_ENABLED"

// ErrorAuditStorageUnsupported answers what needs a capability the storage of
// the audit events lacks (ADR 0104 decision 11), never with an empty result.
// Params: capability.
const ErrorAuditStorageUnsupported = "AUDIT_STORAGE_UNSUPPORTED"

// AuditCapabilityChain is the capability param of a storage without the hash
// chain.
const AuditCapabilityChain = "chain"

// ErrorAuditChainBroken is the code of the event that records a prune whose
// rows did not link to the hash chain: they were changed or removed other than
// by the server.
const ErrorAuditChainBroken = "AUDIT_CHAIN_BROKEN"

// ErrorAuditActionNotOwned refuses an extension audit write whose action does
// not carry the extension's own "<extension>." prefix (ADR 0104 decision 5).
// Params: extension, action.
const ErrorAuditActionNotOwned = "AUDIT_ACTION_NOT_OWNED"

// ErrorAuditObjectKindNotOwned refuses an extension audit write whose object
// kind does not carry the extension's own "<extension>.<type>" prefix (ADR
// 0104 decision 5). Params: extension, object_kind.
const ErrorAuditObjectKindNotOwned = "AUDIT_OBJECT_KIND_NOT_OWNED"

// ErrorAuditTrimPaused warns that age-based audit trimming is paused because
// the wall clock jumped ahead of boot time by more than an hour (ADR 0104
// decision 6). Params: clock_jump_seconds.
const ErrorAuditTrimPaused = "AUDIT_TRIM_PAUSED"

// ErrorAuditSizeNearLimit warns that the audit_events table has reached its
// row warning threshold (ADR 0104 decision 6). Params: rows, limit_rows.
const ErrorAuditSizeNearLimit = "AUDIT_SIZE_NEAR_LIMIT"

// ErrorAuditTrimmedEarly warns that audit events were deleted by the size cap
// before reaching the configured retention days (ADR 0104 decision 6).
// Params: retention_days, kept_days, last_trim_at.
const ErrorAuditTrimmedEarly = "AUDIT_TRIMMED_EARLY"

// AuditNotEnabled is the ErrorAuditNotEnabled answer.
func AuditNotEnabled() *ProductError {
	return NewProductError(ErrorAuditNotEnabled, "this server does not keep audit events", nil)
}

// AuditStorageUnsupported is the ErrorAuditStorageUnsupported answer for the
// capability that is missing.
func AuditStorageUnsupported(capability string) *ProductError {
	return NewProductError(ErrorAuditStorageUnsupported,
		"the storage of the audit events does not support this: "+capability,
		map[string]any{"capability": capability})
}

// AuditFilterInvalid refuses a read of audit events for one of its parameters:
// a filter, the limit or the cursor. detail says what the field must be; it
// never repeats the value.
func AuditFilterInvalid(field, detail string, cause error) *ProductError {
	return WrapProductError(ErrorFieldInvalid, field+" "+detail, map[string]any{"field": field, "detail": detail}, cause)
}

// auditReadRetry is how long a client waits before it asks again for audit
// events that could not be read.
const auditReadRetry = 5 * time.Second

// AuditUnavailable answers a read whose storage failed or took too long: a
// refusal the client may send again, since a read changes nothing. The cause is
// for the log: it may name the database and what is in it, so the text does not
// repeat it.
func AuditUnavailable(cause error) *Refusal {
	return Retryable(ErrorServiceUnavailable, auditReadRetry, nil, "the audit events cannot be read now").Wrapping(cause)
}

// AuditRequired is the ErrorAuditRequired refusal of a database whose marker
// is at stored.
func AuditRequired(marker string, stored int) *ProductError {
	return NewProductError(ErrorAuditRequired,
		"this database keeps audit events and this build does not record them; run a build that records audit events",
		map[string]any{"marker": marker, "stored_version": stored})
}

// AuditActionNotOwned is the ErrorAuditActionNotOwned refusal.
func AuditActionNotOwned(extension, action string) *ProductError {
	return NewProductError(ErrorAuditActionNotOwned,
		"audit action "+action+" does not belong to extension "+extension,
		map[string]any{"extension": extension, "action": action})
}

// AuditObjectKindNotOwned is the ErrorAuditObjectKindNotOwned refusal.
func AuditObjectKindNotOwned(extension, kind string) *ProductError {
	return NewProductError(ErrorAuditObjectKindNotOwned,
		"audit object kind "+kind+" does not belong to extension "+extension,
		map[string]any{"extension": extension, "object_kind": kind})
}

// AuditTrimPaused is the ErrorAuditTrimPaused warning.
func AuditTrimPaused(clockJumpSeconds int64) *ProductError {
	return NewProductError(ErrorAuditTrimPaused,
		"age-based audit trimming is paused because the wall clock jumped forward",
		map[string]any{"clock_jump_seconds": clockJumpSeconds})
}

// AuditSizeNearLimit is the ErrorAuditSizeNearLimit warning.
func AuditSizeNearLimit(rows, limitRows int64) *ProductError {
	return NewProductError(ErrorAuditSizeNearLimit,
		"the audit log is approaching its row limit",
		map[string]any{"rows": rows, "limit_rows": limitRows})
}

// AuditTrimmedEarly is the ErrorAuditTrimmedEarly warning.
func AuditTrimmedEarly(retentionDays int, keptDays, lastTrimAt int64) *ProductError {
	return NewProductError(ErrorAuditTrimmedEarly,
		"oldest audit events were trimmed before the configured retention window due to the size limit",
		map[string]any{"retention_days": retentionDays, "kept_days": keptDays, "last_trim_at": lastTrimAt})
}
