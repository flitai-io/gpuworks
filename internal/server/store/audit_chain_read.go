package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// AuditChainRow is one stored row of audit_events with its exact nullable
// fields and chain metadata, for Host.AuditEventsAcrossTenants and verifiable
// NDJSON export (ADR 0104 decisions 7 & 10).
type AuditChainRow struct {
	ID                  uint64
	At                  int64
	TenantID            uint
	ActorKind           string
	ActorUserID         *uint
	ActorName           string
	OnBehalfOf          *string
	Action              string
	ObjectKind          *string
	ObjectID            *string
	ObjectName          *string
	Result              string
	Code                *string
	RetentionDaysBefore *int
	RetentionDaysAfter  *int
	RequestID           *string
	ClientAddr          *string
	PeerAddr            *string
	CredentialRef       *string
	AnchorHash          *string // 64-char hex or nil
	HashVersion         int
	PrevHash            string // 64-char hex
	Hash                string // 64-char hex
}

func auditChainRowOf(row *AuditEvent) AuditChainRow {
	var anchor *string
	if len(row.AnchorHash) > 0 {
		h := hex.EncodeToString(row.AnchorHash)
		anchor = &h
	}
	return AuditChainRow{
		ID:                  row.ID,
		At:                  row.At,
		TenantID:            uint(row.TenantID),
		ActorKind:           row.ActorKind,
		ActorUserID:         row.ActorUserID,
		ActorName:           row.ActorName,
		OnBehalfOf:          row.OnBehalfOf,
		Action:              row.Action,
		ObjectKind:          row.ObjectKind,
		ObjectID:            row.ObjectID,
		ObjectName:          row.ObjectName,
		Result:              row.Result,
		Code:                row.Code,
		RetentionDaysBefore: row.RetentionDaysBefore,
		RetentionDaysAfter:  row.RetentionDaysAfter,
		RequestID:           row.RequestID,
		ClientAddr:          row.ClientAddr,
		PeerAddr:            row.PeerAddr,
		CredentialRef:       row.CredentialRef,
		AnchorHash:          anchor,
		HashVersion:         row.HashVersion,
		PrevHash:            hex.EncodeToString(row.PrevHash),
		Hash:                hex.EncodeToString(row.Hash),
	}
}

// ReadAuditChainAfter reads up to limit events across all tenants in ascending
// id order starting after afterID (ADR 0104 decision 7). If rows after
// afterID were already pruned, it returns from the oldest remaining row
// without error so the caller can detect the gap from the first returned id.
func (s *Store) ReadAuditChainAfter(ctx context.Context, afterID uint64, limit int) ([]AuditChainRow, error) {
	storage, err := s.auditStorage()
	if err != nil {
		return nil, err
	}
	chain, ok := storage.(chainedAudit)
	if !ok || !storage.Capabilities().Chain {
		return nil, messages.AuditStorageUnsupported(messages.AuditCapabilityChain)
	}
	if limit < 0 || limit > auditlog.MaxLimit {
		return nil, messages.AuditFilterInvalid("limit", fmt.Sprintf("must be between 1 and %d", auditlog.MaxLimit), auditlog.ErrInvalidQuery)
	}
	if limit == 0 {
		limit = auditlog.DefaultLimit
	}
	return chain.readAuditChainAfter(ctx, afterID, limit)
}

// ResolveAuditExportRange resolves the contiguous [fromID, toID) chain range
// for an unfiltered platform NDJSON export at instant now (ADR 0104 decision
// 10). Each boundary is the first row in (at, id) order with at >= t and
// at <= now + 1h, via idx_audit_events_at; absent boundaries land at head+1.
func (s *Store) ResolveAuditExportRange(ctx context.Context, fromMS, toMS int64, now time.Time) (fromID, toID uint64, err error) {
	storage, err := s.auditStorage()
	if err != nil {
		return 0, 0, err
	}
	chain, ok := storage.(chainedAudit)
	if !ok || !storage.Capabilities().Chain {
		return 0, 0, messages.AuditStorageUnsupported(messages.AuditCapabilityChain)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return chain.resolveAuditExportRange(ctx, fromMS, toMS, now.UnixMilli())
}

// ReadAuditChainRange reads up to limit rows with id in [fromID, toID) in a
// single read transaction together with the oldest remaining id in the table
// (0 when empty), so an export detects concurrent trimming that overran its
// cursor.
func (s *Store) ReadAuditChainRange(ctx context.Context, fromID, toID uint64, limit int) ([]AuditChainRow, uint64, error) {
	storage, err := s.auditStorage()
	if err != nil {
		return nil, 0, err
	}
	chain, ok := storage.(chainedAudit)
	if !ok || !storage.Capabilities().Chain {
		return nil, 0, messages.AuditStorageUnsupported(messages.AuditCapabilityChain)
	}
	if limit <= 0 || limit > auditlog.MaxLimit {
		limit = auditlog.MaxLimit
	}
	return chain.readAuditChainRange(ctx, fromID, toID, limit)
}

func (m mainAuditStorage) readAuditChainAfter(ctx context.Context, afterID uint64, limit int) ([]AuditChainRow, error) {
	rows, err := readAuditRows(
		acrossTenants(m.s.reader().WithContext(ctx)).auditEvents().
			Where("id > ?", afterID).
			Order("audit_events.id ASC").
			Limit(limit),
	)
	if err != nil {
		return nil, fmt.Errorf("read audit chain after %d: %w", afterID, err)
	}
	out := make([]AuditChainRow, len(rows))
	for i := range rows {
		out[i] = auditChainRowOf(&rows[i].AuditEvent)
	}
	return out, nil
}

func (m mainAuditStorage) resolveAuditExportRange(ctx context.Context, fromMS, toMS, nowMS int64) (fromID, toID uint64, err error) {
	horizon := nowMS + auditlog.FutureMargin.Milliseconds()
	err = m.s.reader().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		head, err := readAuditHead(tx)
		if err != nil {
			return err
		}
		afterHead := head.ID + 1
		if head.ID == 0 {
			fromID, toID = 1, 1
			return nil
		}
		lookupBoundary := func(targetMS int64) (uint64, error) {
			if targetMS > horizon {
				return afterHead, nil
			}
			var found []AuditEvent
			err := acrossTenants(tx).auditEvents().
				Clauses(auditIndex("idx_audit_events_at")).
				Select(auditIDColumn).
				Where("at >= ? AND at <= ?", targetMS, horizon).
				Order("audit_events.at ASC, audit_events.id ASC").
				Limit(1).
				Find(&found).Error
			if err != nil {
				return 0, err
			}
			if len(found) == 0 || found[0].ID == 0 {
				return afterHead, nil
			}
			return found[0].ID, nil
		}
		if fromMS == 0 {
			var oldest []AuditEvent
			if err := acrossTenants(tx).auditEvents().Select(auditIDColumn).Where("id > 0").Order("audit_events.id ASC").Limit(1).Find(&oldest).Error; err != nil {
				return err
			}
			if len(oldest) == 0 || oldest[0].ID == 0 {
				fromID = afterHead
			} else {
				fromID = oldest[0].ID
			}
		} else {
			if fromID, err = lookupBoundary(fromMS); err != nil {
				return err
			}
		}
		if toMS == 0 {
			toID = afterHead
		} else {
			if toID, err = lookupBoundary(toMS); err != nil {
				return err
			}
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true})
	return fromID, toID, err
}

func (m mainAuditStorage) readAuditChainRange(ctx context.Context, fromID, toID uint64, limit int) ([]AuditChainRow, uint64, error) {
	var out []AuditChainRow
	var oldestID uint64
	err := m.s.reader().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		events := acrossTenants(tx).auditEvents().Session(&gorm.Session{})
		var oldest []AuditEvent
		if err := events.Select(auditIDColumn).Where("id > 0").Order("audit_events.id ASC").Limit(1).Find(&oldest).Error; err != nil {
			return err
		}
		if len(oldest) > 0 {
			oldestID = oldest[0].ID
		}
		if fromID >= toID {
			return nil
		}
		rows, err := readAuditRows(events.Where("id >= ? AND id < ?", fromID, toID).Order("audit_events.id ASC").Limit(limit))
		if err != nil {
			return err
		}
		out = make([]AuditChainRow, len(rows))
		for i := range rows {
			out[i] = auditChainRowOf(&rows[i].AuditEvent)
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true})
	return out, oldestID, err
}
