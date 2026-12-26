package dto

import "time"

// AuditEvent is one audit event as its tenant reads it (ADR 0104): who did
// what to which object, from where, and how it ended. A fact the event does
// not have is left out. It has neither the id nor the hashes of the stored
// row, and not the address of the platform's proxy.
type AuditEvent struct {
	// At is left out only for a stored row whose time was damaged.
	At *time.Time `json:"at,omitempty"`
	// ActorName is empty when the name was not known. OnBehalfOf is what sent
	// the request for the actor.
	ActorKind   string `json:"actor_kind"`
	ActorUserID uint   `json:"actor_user_id,omitempty"`
	ActorName   string `json:"actor_name"`
	OnBehalfOf  string `json:"on_behalf_of,omitempty"`
	Action      string `json:"action"`
	ObjectKind  string `json:"object_kind,omitempty"`
	ObjectID    string `json:"object_id,omitempty"`
	ObjectName  string `json:"object_name,omitempty"`
	// Code is the product code of a result that is not ok.
	Result string `json:"result"`
	Code   string `json:"code,omitempty"`
	// The days a change of the audit retention replaced and set.
	RetentionDaysBefore *int   `json:"retention_days_before,omitempty"`
	RetentionDaysAfter  *int   `json:"retention_days_after,omitempty"`
	RequestID           string `json:"request_id,omitempty"`
	ClientAddr          string `json:"client_addr,omitempty"`
	// CredentialRef names the credential used; it is no secret.
	CredentialRef string `json:"credential_ref,omitempty"`
}

// PlatformAuditEvent is an AuditEvent as the platform's administrators read
// it: with its tenant, and with the address of the proxy that forwarded the
// request. TenantID is 0 only for a stored row whose tenant was damaged.
type PlatformAuditEvent struct {
	AuditEvent
	TenantID uint   `json:"tenant_id"`
	PeerAddr string `json:"peer_addr,omitempty"`
}

// AuditVocabulary is what a core audit event can say, for the filters and the
// texts of a page that shows events (ADR 0104). An extension's own actions and
// object kinds are not in it. The core locales have a text for every value, in
// the namespace auditEvents.
type AuditVocabulary struct {
	Actions     []AuditAction `json:"actions"`
	ObjectKinds []string      `json:"object_kinds"`
	Results     []string      `json:"results"`
	ActorKinds  []string      `json:"actor_kinds"`
}

// AuditAction is an action of audit events with the kinds of the objects its
// events can name; an event of it may also name none.
type AuditAction struct {
	Name        string   `json:"name"`
	ObjectKinds []string `json:"object_kinds"`
}

// ChainedAuditEvent is an event returned by the privileged cross-tenant
// ascending read (Host.AuditEventsAcrossTenants; ADR 0104 decision 7). It
// includes the chain position and hex-encoded hashes for off-database
// archiving, signing and forwarding.
type ChainedAuditEvent struct {
	PlatformAuditEvent
	ID          uint64 `json:"id"`
	HashVersion int    `json:"hash_version"`
	PrevHash    string `json:"prev_hash"`
	Hash        string `json:"hash"`
	AnchorHash  string `json:"anchor_hash,omitempty"`
}

// AuditRetentionWarning is one product-coded retention warning derived from
// the current table state and leader clock guard (ADR 0104 decision 6).
type AuditRetentionWarning struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Params  map[string]any `json:"params,omitempty"`
}

// AuditRetentionStatus is the current audit retention setting, table usage
// estimate and active warnings (Host.AuditRetention; ADR 0104 decision 6 & 11).
// When the storage lacks TrimBySize, Rows, LimitRows and EstimatedBytes are
// nil (omitted, never 0).
type AuditRetentionStatus struct {
	RetentionDays  int                     `json:"retention_days"`
	MinDays        int                     `json:"min_days"`
	MaxDays        int                     `json:"max_days"`
	Rows           *int64                  `json:"rows,omitempty"`
	LimitRows      *int64                  `json:"limit_rows,omitempty"`
	EstimatedBytes *int64                  `json:"estimated_bytes,omitempty"`
	OldestAt       *time.Time              `json:"oldest_at,omitempty"`
	Warnings       []AuditRetentionWarning `json:"warnings"`
}

// AuditChainBreak is one row that failed hash-chain verification (ADR 0104
// decision 10).
type AuditChainBreak struct {
	Code string `json:"code"`
	ID   uint64 `json:"id"`
}

// AuditVerifyResult is what one online verification page found
// (Host.VerifyAuditChain; ADR 0104 decision 10).
type AuditVerifyResult struct {
	Checked                  int64             `json:"checked"`
	Done                     bool              `json:"done"`
	NextCursor               string            `json:"next_cursor,omitempty"`
	Broken                   []AuditChainBreak `json:"broken"`
	TrimmedDuringVerify      int64             `json:"trimmed_during_verify"`
	FailedAnchors            []uint64          `json:"failed_anchors"`
	OldestAt                 *time.Time        `json:"oldest_at,omitempty"`
	StartAnchorAt            *time.Time        `json:"start_anchor_at,omitempty"`
	StartAnchorAction        string            `json:"start_anchor_action,omitempty"`
	StartAnchorRemainingRows int64             `json:"start_anchor_remaining_rows,omitempty"`
	HeadID                   uint64            `json:"head_id,omitempty"`
	HeadHash                 string            `json:"head_hash,omitempty"`
}
