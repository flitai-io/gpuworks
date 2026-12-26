package auditaccess

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// ExportFormat selects the wire format of Host.ExportAuditEvents.
type ExportFormat string

const (
	ExportFormatNDJSON ExportFormat = "ndjson"
	ExportFormatCSV    ExportFormat = "csv"
)

// ExportFilter chooses which events Host.ExportAuditEvents streams.
type ExportFilter = PlatformFilter

// ChainRow is auditlog.ChainRow.
type ChainRow = auditlog.ChainRow

// ChainRowToDTO converts r to a dto.ChainedAuditEvent for
// Host.AuditEventsAcrossTenants.
func ChainRowToDTO(r ChainRow) dto.ChainedAuditEvent {
	var at *time.Time
	if r.At != 0 {
		t := time.UnixMilli(r.At).UTC()
		at = &t
	}
	var userID uint
	if r.ActorUserID != nil {
		userID = *r.ActorUserID
	}
	ev := dto.AuditEvent{
		At: at, ActorKind: r.ActorKind, ActorUserID: userID, ActorName: r.ActorName,
		OnBehalfOf: derefStr(r.OnBehalfOf), Action: r.Action,
		ObjectKind: derefStr(r.ObjectKind), ObjectID: derefStr(r.ObjectID), ObjectName: derefStr(r.ObjectName),
		Result: r.Result, Code: derefStr(r.Code),
		RetentionDaysBefore: r.RetentionDaysBefore, RetentionDaysAfter: r.RetentionDaysAfter,
		RequestID: derefStr(r.RequestID), ClientAddr: derefStr(r.ClientAddr), CredentialRef: derefStr(r.CredentialRef),
	}
	return dto.ChainedAuditEvent{
		PlatformAuditEvent: dto.PlatformAuditEvent{AuditEvent: ev, TenantID: r.TenantID, PeerAddr: derefStr(r.PeerAddr)},
		ID:                 r.ID, HashVersion: r.HashVersion, PrevHash: r.PrevHash, Hash: r.Hash, AnchorHash: derefStr(r.AnchorHash),
	}
}

// ChainRowsToDTO converts rows to []dto.ChainedAuditEvent.
func ChainRowsToDTO(rows []ChainRow) []dto.ChainedAuditEvent {
	out := make([]dto.ChainedAuditEvent, len(rows))
	for i, r := range rows {
		out[i] = ChainRowToDTO(r)
	}
	return out
}

// ChainEventsAfter reads chained audit rows via read and converts them to DTOs.
func ChainEventsAfter(ctx context.Context, afterID uint64, limit int, read func(context.Context, uint64, int) ([]ChainRow, error)) ([]dto.ChainedAuditEvent, error) {
	rows, err := read(ctx, afterID, limit)
	if err != nil {
		return nil, err
	}
	return ChainRowsToDTO(rows), nil
}

// ExportAndAudit runs Export and, once streaming starts, invokes record with
// the self-audit result and product error code.
func ExportAndAudit(ctx context.Context, src ExportSource, f ExportFilter, format ExportFormat, w io.Writer, now time.Time, record func(context.Context, string, string)) error {
	started, err := Export(ctx, src, f, format, w, now)
	if started && record != nil {
		result, code := auditlog.ResultOK, ""
		if err != nil {
			result, code = auditlog.ResultFailed, messages.ErrorInternal
		}
		record(ctx, result, code)
	}
	return err
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ExportSource supplies the read-pool queries Host.ExportAuditEvents uses.
// *store.Store implements this directly.
type ExportSource interface {
	AuditReader() (auditlog.Reader, error)
	ResolveAuditExportRange(ctx context.Context, fromMS, toMS int64, now time.Time) (fromID, toID uint64, err error)
	ReadAuditChainRange(ctx context.Context, fromID, toID uint64, limit int) (rows []ChainRow, oldestID uint64, err error)
}

// ErrExportTrimOverrun reports that concurrent retention trimming removed rows
// ahead of an in-progress verifiable export; no summary line is written.
var ErrExportTrimOverrun = errors.New("audit export interrupted: retention trimmed past export position")

// verifiableExportRow is the JSON shape of one event line in an unfiltered
// platform NDJSON export. Nullable columns have no omitempty so NULL encodes
// as JSON null, distinct from "" for canonical v1 hash verification.
type verifiableExportRow struct {
	ID                  uint64  `json:"id"`
	At                  int64   `json:"at"`
	TenantID            uint    `json:"tenant_id"`
	ActorKind           string  `json:"actor_kind"`
	ActorUserID         *uint   `json:"actor_user_id"`
	ActorName           string  `json:"actor_name"`
	OnBehalfOf          *string `json:"on_behalf_of"`
	Action              string  `json:"action"`
	ObjectKind          *string `json:"object_kind"`
	ObjectID            *string `json:"object_id"`
	ObjectName          *string `json:"object_name"`
	Result              string  `json:"result"`
	Code                *string `json:"code"`
	RetentionDaysBefore *int    `json:"retention_days_before"`
	RetentionDaysAfter  *int    `json:"retention_days_after"`
	RequestID           *string `json:"request_id"`
	ClientAddr          *string `json:"client_addr"`
	PeerAddr            *string `json:"peer_addr"`
	CredentialRef       *string `json:"credential_ref"`
	AnchorHash          *string `json:"anchor_hash"`
	HashVersion         int     `json:"hash_version"`
	PrevHash            string  `json:"prev_hash"`
	Hash                string  `json:"hash"`
}

type exportSummary struct {
	Summary  bool   `json:"summary"`
	Count    int64  `json:"count"`
	FromID   uint64 `json:"from_id,omitempty"`
	ToID     uint64 `json:"to_id,omitempty"`
	FirstID  uint64 `json:"first_id,omitempty"`
	LastID   uint64 `json:"last_id,omitempty"`
	LastHash string `json:"last_hash,omitempty"`
}

// Export streams audit events to w according to the caller in ctx, filter f
// and format (ADR 0104 decisions 7, 10 & 11). started is true once auth,
// filter validation and audit-enabled checks passed and export execution began
// (meaning the caller should record an audit.read self-audit event).
func Export(ctx context.Context, src ExportSource, f ExportFilter, format ExportFormat, w io.Writer, now time.Time) (started bool, err error) {
	callerTenant, platformAdmin, err := CallerInfo(ctx)
	if err != nil {
		return false, err
	}
	if format == "" {
		format = ExportFormatNDJSON
	}
	if format != ExportFormatNDJSON && format != ExportFormatCSV {
		return false, messages.AuditFilterInvalid("format", "must be ndjson or csv", auditlog.ErrInvalidQuery)
	}
	var scope auditlog.Scope
	if platformAdmin {
		if f.TenantID != 0 {
			scope = auditlog.Tenant(f.TenantID)
		} else {
			scope = auditlog.AllTenants()
		}
	} else {
		switch {
		case f.TenantID != 0:
			return false, messages.AuditFilterInvalid("tenant_id", "is only allowed for platform administrators", auditlog.ErrInvalidQuery)
		case f.ClientAddr != "":
			return false, messages.AuditFilterInvalid("client_addr", "is only allowed for platform administrators", auditlog.ErrInvalidQuery)
		case f.CredentialRef != "":
			return false, messages.AuditFilterInvalid("credential_ref", "is only allowed for platform administrators", auditlog.ErrInvalidQuery)
		}
		scope = auditlog.Tenant(callerTenant)
	}
	q, err := f.query(scope, auditlog.MaxLimit)
	if err != nil {
		return false, err
	}
	q.Order = auditlog.OldestFirst

	reader, err := src.AuditReader()
	if err != nil {
		return false, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	unfiltered := f.ActorUserID == 0 && f.Action == "" && f.ObjectKind == "" && f.ObjectID == "" &&
		f.Result == "" && f.ClientAddr == "" && f.CredentialRef == ""
	if platformAdmin && scope.All() && unfiltered && format == ExportFormatNDJSON && reader.Capabilities().Chain {
		return true, exportVerifiableNDJSON(ctx, src, q.From, q.To, now, w)
	}
	return true, exportQueried(ctx, reader, q, platformAdmin, format, w)
}

func exportVerifiableNDJSON(ctx context.Context, src ExportSource, fromMS, toMS int64, now time.Time, w io.Writer) error {
	fromID, toID, err := src.ResolveAuditExportRange(ctx, fromMS, toMS, now)
	if err != nil {
		return messages.AuditUnavailable(err)
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	var count int64
	var firstID, lastID uint64
	var lastHash string
	nextID := fromID
	for nextID < toID {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, oldestID, err := src.ReadAuditChainRange(ctx, nextID, toID, auditlog.MaxLimit)
		if err != nil {
			return messages.AuditUnavailable(err)
		}
		if oldestID > nextID || len(rows) == 0 || rows[0].ID != nextID {
			return ErrExportTrimOverrun
		}
		for i := range rows {
			r := rows[i]
			if r.ID != nextID {
				return ErrExportTrimOverrun
			}
			if err := enc.Encode(verifiableExportRow(r)); err != nil {
				return err
			}
			if count == 0 {
				firstID = r.ID
			}
			lastID = r.ID
			lastHash = r.Hash
			count++
			nextID++
		}
	}
	return enc.Encode(exportSummary{
		Summary: true, Count: count, FromID: fromID, ToID: toID,
		FirstID: firstID, LastID: lastID, LastHash: lastHash,
	})
}

func exportQueried(ctx context.Context, reader auditlog.Reader, q auditlog.Query, platformAdmin bool, format ExportFormat, w io.Writer) error {
	tenant, one := q.Scope.TenantID()
	var enc *json.Encoder
	var cw *csv.Writer
	if format == ExportFormatNDJSON {
		enc = json.NewEncoder(w)
		enc.SetEscapeHTML(false)
	} else {
		cw = csv.NewWriter(w)
		header := []string{"at", "actor_kind", "actor_user_id", "actor_name", "on_behalf_of", "action", "object_kind", "object_id", "object_name", "result", "code", "retention_days_before", "retention_days_after", "request_id", "client_addr", "credential_ref"}
		if platformAdmin {
			header = append(header, "tenant_id", "peer_addr")
		}
		if err := cw.Write(header); err != nil {
			return err
		}
	}
	var count int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := reader.Query(ctx, q)
		if err != nil {
			return messages.AuditUnavailable(err)
		}
		for i := range page.Events {
			e := &page.Events[i]
			if one && e.TenantID != tenant {
				return messages.AuditUnavailable(fmt.Errorf("audit storage returned tenant %d for tenant %d export", e.TenantID, tenant))
			}
			if format == ExportFormatNDJSON {
				var line any
				if platformAdmin {
					line = dto.PlatformAuditEvent{AuditEvent: tenantEvent(e), TenantID: e.TenantID, PeerAddr: e.PeerAddr}
				} else {
					line = tenantEvent(e)
				}
				if err := enc.Encode(line); err != nil {
					return err
				}
			} else {
				if err := cw.Write(csvRow(e, platformAdmin)); err != nil {
					return err
				}
			}
			count++
		}
		if page.Next == "" {
			break
		}
		q.After = page.Next
	}
	if format == ExportFormatCSV {
		cw.Flush()
		return cw.Error()
	}
	return enc.Encode(exportSummary{Summary: true, Count: count})
}

func csvRow(e *auditlog.Event, platformAdmin bool) []string {
	at := ""
	if e.At != 0 {
		at = time.UnixMilli(e.At).UTC().Format(time.RFC3339Nano)
	}
	userID := ""
	if e.ActorUserID != 0 {
		userID = strconv.FormatUint(uint64(e.ActorUserID), 10)
	}
	retBefore, retAfter := "", ""
	if e.RetentionDaysBefore != nil {
		retBefore = strconv.Itoa(*e.RetentionDaysBefore)
	}
	if e.RetentionDaysAfter != nil {
		retAfter = strconv.Itoa(*e.RetentionDaysAfter)
	}
	row := []string{
		at, e.ActorKind, userID, e.ActorName, e.OnBehalfOf,
		e.Action, e.ObjectKind, e.ObjectID, e.ObjectName,
		e.Result, e.Code, retBefore, retAfter,
		e.RequestID, e.ClientAddr, e.CredentialRef,
	}
	if platformAdmin {
		row = append(row, strconv.FormatUint(uint64(e.TenantID), 10), e.PeerAddr)
	}
	return row
}
