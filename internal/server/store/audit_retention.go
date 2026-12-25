package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Audit retention bounds and main-database row cap (ADR 0104 decisions 6 & 8).
//
// Measured on the real audit_events schema with all 9 indexes
// (TestMeasureAuditEventRowBytes):
//   - realistic management writes (90% ok / 10% refused): 433.4 bytes/row
//   - worst-case long-text rows (all text columns near max): 2,773.0 bytes/row
//
// AuditMaxRows = 500,000 keeps realistic traffic at ~217 MB (~270 MiB with
// page reuse after repeated size-trim cycles) and even heavy 1.5 KiB/row
// traffic at ~750 MB, safely under the 1 GiB offline cluster backup cap
// (maxOfflineDatabaseBytes) with headroom for other tables and between-pass
// writes. AuditWarnRows = 350,000 leaves 150,000 rows of warning runway
// (36 hours at 100k rows/day, 15 days at 10k rows/day).
const (
	AuditRetentionDefaultDays = 180
	AuditRetentionMinDays     = 30
	AuditRetentionMaxDays     = 1825

	AuditMaxRows  int64 = 500_000
	AuditWarnRows int64 = 350_000
)

// auditEstimatedBytesScale approximates SQLite table + 9-index storage bytes
// from a row's raw payload length. Measured ratio on real schema: 2.16x for
// realistic rows and 2.09x for long-text rows.
const (
	auditEstimatedBytesNum   = 215
	auditEstimatedBytesDen   = 100
	auditEstimatedRowFixed   = 100
	auditAvgSampleRows       = 200
	auditMillisPerDay        = int64(24 * time.Hour / time.Millisecond)
	auditRowPayloadFixedSize = 96 // id, at, tenant_id, hash_version, prev_hash(32), hash(32)
)

// AuditRetentionWarning is one active retention warning with typed params.
type AuditRetentionWarning struct {
	Code    string
	Message string
	Params  map[string]any
}

// AuditRetentionInfo is the current audit retention setting, usage estimate
// and warnings (ADR 0104 decisions 6 & 11). Rows, LimitRows and EstimatedBytes
// are nil when the storage lacks TrimBySize.
type AuditRetentionInfo struct {
	RetentionDays  int
	MinDays        int
	MaxDays        int
	Rows           *int64
	LimitRows      *int64
	EstimatedBytes *int64
	OldestAt       *int64 // Unix ms UTC; nil when empty
	Warnings       []AuditRetentionWarning
}

// AuditTrimResult summarizes one bounded leader maintenance pass over
// audit_events.
type AuditTrimResult struct {
	AgeDeleted     int64
	SizeDeleted    int64
	More           bool
	RetentionDays  int
	Rows           *int64
	LimitRows      *int64
	WarnRows       *int64
	NearLimit      bool
	OldestAt       *int64
	LastSizeTrimAt *int64
}

// auditTableStats is the O(1) summary of audit_events read on the read pool.
type auditTableStats struct {
	rows           int64
	estimatedBytes int64
	oldestAt       int64
	lastSizeTrimAt int64
}

// sizeTrimmedAudit is what a storage that declares TrimBySize must also be.
type sizeTrimmedAudit interface {
	trimAuditBySize(ctx context.Context, maxRows, now int64) (deleted int, more bool, err error)
	auditTableStats(ctx context.Context) (auditTableStats, error)
}

// SetAuditSizeLimits overrides the row limit and warning threshold on s, for
// tests that exercise size trimming and warnings without writing 500k rows.
func (s *Store) SetAuditSizeLimits(maxRows, warnRows int64) {
	if s == nil || s.storeState == nil || s.audit == nil {
		return
	}
	s.audit.maxRows = maxRows
	s.audit.warnRows = warnRows
}

func (s *Store) auditSizeLimits() (maxRows, warnRows int64) {
	if s == nil || s.storeState == nil || s.audit == nil || s.audit.maxRows <= 0 {
		return AuditMaxRows, AuditWarnRows
	}
	return s.audit.maxRows, s.audit.warnRows
}

// AuditRetentionDays returns the configured audit retention in days, or
// AuditRetentionDefaultDays when unset or corrupted. A read error is returned.
func (s *Store) AuditRetentionDays() (int, error) {
	raw, err := s.LookupSetting(SettingAuditRetentionDays)
	if err != nil {
		return AuditRetentionDefaultDays, fmt.Errorf("read audit retention setting: %w", err)
	}
	return decodeAuditRetentionDays(raw), nil
}

func decodeAuditRetentionDays(raw string) int {
	if raw == "" {
		return AuditRetentionDefaultDays
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < AuditRetentionMinDays || days > AuditRetentionMaxDays {
		return AuditRetentionDefaultDays
	}
	return days
}

// SetAuditRetentionDays validates days, updates SettingAuditRetentionDays and
// records audit.retention_set (with before/after days) in the same transaction.
// When days equals the current setting it is a no-op and marks the audit mark
// unchanged so no duplicate event is written.
func (s *Store) SetAuditRetentionDays(ctx context.Context, a Audit, days int) (before, after int, changed bool, err error) {
	if !s.keepsAudit() {
		return 0, 0, false, messages.AuditNotEnabled()
	}
	if days < AuditRetentionMinDays || days > AuditRetentionMaxDays {
		return 0, 0, false, messages.AuditFilterInvalid(
			"retention_days",
			fmt.Sprintf("must be between %d and %d", AuditRetentionMinDays, AuditRetentionMaxDays),
			nil,
		)
	}
	a.Action = auditlog.ActionRetentionSet
	err = s.auditedTx(ctx, a, s.withBusinessWriteTx, func(tx *gorm.DB, rec *auditTx) error {
		var row Setting
		txErr := tx.Where("key = ?", SettingAuditRetentionDays.String()).First(&row).Error
		switch {
		case errors.Is(txErr, gorm.ErrRecordNotFound):
			before = AuditRetentionDefaultDays
		case txErr != nil:
			return txErr
		default:
			before = decodeAuditRetentionDays(row.Value)
		}
		after = days
		if before == after {
			changed = false
			rec.unchanged()
			return nil
		}
		changed = true
		setting := Setting{
			Key:       SettingAuditRetentionDays.String(),
			Value:     strconv.Itoa(days),
			UpdatedAt: tx.NowFunc().UTC(),
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
		}).Create(&setting).Error; err != nil {
			return err
		}
		return rec.okRetention(SettingAuditObject(SettingAuditRetentionDays), before, after)
	})
	return before, after, changed, err
}

// AuditRetentionStatus returns the retention setting, O(1) table usage
// estimate (when supported) and active warnings (ADR 0104 decisions 6 & 11).
func (s *Store) AuditRetentionStatus(ctx context.Context, clockJumpSeconds int64, now time.Time) (AuditRetentionInfo, error) {
	storage, err := s.auditStorage()
	if err != nil {
		return AuditRetentionInfo{}, err
	}
	days, err := s.AuditRetentionDays()
	if err != nil {
		return AuditRetentionInfo{}, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowMS := now.UnixMilli()
	info := AuditRetentionInfo{
		RetentionDays: days,
		MinDays:       AuditRetentionMinDays,
		MaxDays:       AuditRetentionMaxDays,
		Warnings:      []AuditRetentionWarning{},
	}
	if clockJumpSeconds > 0 {
		w := messages.AuditTrimPaused(clockJumpSeconds)
		info.Warnings = append(info.Warnings, AuditRetentionWarning{
			Code: w.Code(), Message: w.Error(), Params: w.Params(),
		})
	}
	caps := storage.Capabilities()
	if caps.TrimBySize {
		sz, ok := storage.(sizeTrimmedAudit)
		if !ok {
			return AuditRetentionInfo{}, messages.AuditStorageUnsupported("trim_by_size")
		}
		stats, err := sz.auditTableStats(ctx)
		if err != nil {
			return AuditRetentionInfo{}, fmt.Errorf("read audit table stats: %w", err)
		}
		maxRows, warnRows := s.auditSizeLimits()
		rows, limit, est := stats.rows, maxRows, stats.estimatedBytes
		info.Rows, info.LimitRows, info.EstimatedBytes = &rows, &limit, &est
		if stats.oldestAt > 0 {
			oldest := stats.oldestAt
			info.OldestAt = &oldest
		}
		if stats.rows >= warnRows {
			w := messages.AuditSizeNearLimit(stats.rows, maxRows)
			info.Warnings = append(info.Warnings, AuditRetentionWarning{
				Code: w.Code(), Message: w.Error(), Params: w.Params(),
			})
		}
		if stats.lastSizeTrimAt > 0 && nowMS-stats.lastSizeTrimAt < int64(days)*auditMillisPerDay {
			var keptDays int64
			if stats.oldestAt > 0 && nowMS > stats.oldestAt {
				keptDays = (nowMS - stats.oldestAt) / auditMillisPerDay
			}
			w := messages.AuditTrimmedEarly(days, keptDays, stats.lastSizeTrimAt)
			info.Warnings = append(info.Warnings, AuditRetentionWarning{
				Code: w.Code(), Message: w.Error(), Params: w.Params(),
			})
		}
		return info, nil
	}
	// Storage lacks TrimBySize (decision 11): leave row count, limit and
	// estimated bytes unset (nil), omit size warnings, and read oldest_at if
	// available.
	page, err := storage.Query(ctx, auditlog.Query{
		Scope: auditlog.AllTenants(),
		Order: auditlog.OldestFirst,
		Limit: 1,
	})
	if err != nil {
		return AuditRetentionInfo{}, fmt.Errorf("read oldest audit event: %w", err)
	}
	if len(page.Events) > 0 && page.Events[0].At > 0 {
		oldest := page.Events[0].At
		info.OldestAt = &oldest
	}
	return info, nil
}

// TrimAuditEvents runs one bounded leader trim pass: first age trim (unless
// skipAge is set by the clock-jump guard), then size trim (when supported and
// rows exceed the row cap). It stops when budget elapses or ctx ends, setting
// More=true when another pass should run immediately.
func (s *Store) TrimAuditEvents(
	ctx context.Context,
	now time.Time,
	skipAge bool,
	budget time.Duration,
	onBeforeSizeTrim func(rows, limitRows int64),
) (AuditTrimResult, error) {
	storage, err := s.auditStorage()
	if err != nil {
		return AuditTrimResult{}, err
	}
	days, err := s.AuditRetentionDays()
	if err != nil {
		return AuditTrimResult{}, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowMS := now.UnixMilli()
	cutoffMS := now.Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
	started := time.Now()
	withinBudget := func() bool {
		return budget <= 0 || time.Since(started) < budget
	}

	res := AuditTrimResult{RetentionDays: days}
	if !skipAge {
		for {
			if err := ctx.Err(); err != nil {
				res.More = true
				return res, err
			}
			pruned, err := storage.Prune(ctx, cutoffMS, nowMS, auditPruneBatch)
			res.AgeDeleted += int64(pruned.Events)
			if err != nil {
				return res, err
			}
			if !pruned.More {
				break
			}
			if !withinBudget() {
				res.More = true
				return res, nil
			}
			runtime.Gosched()
		}
	}

	caps := storage.Capabilities()
	if !caps.TrimBySize {
		return res, nil
	}
	sz, ok := storage.(sizeTrimmedAudit)
	if !ok {
		return res, nil
	}
	maxRows, warnRows := s.auditSizeLimits()
	stats, err := sz.auditTableStats(ctx)
	if err != nil {
		return res, fmt.Errorf("read audit table stats before size trim: %w", err)
	}
	rows, limit, warn := stats.rows, maxRows, warnRows
	res.Rows, res.LimitRows, res.WarnRows = &rows, &limit, &warn
	res.NearLimit = stats.rows >= warnRows
	if stats.oldestAt > 0 {
		oldest := stats.oldestAt
		res.OldestAt = &oldest
	}
	if stats.lastSizeTrimAt > 0 {
		last := stats.lastSizeTrimAt
		res.LastSizeTrimAt = &last
	}
	if stats.rows <= maxRows {
		return res, nil
	}
	if onBeforeSizeTrim != nil {
		onBeforeSizeTrim(stats.rows, maxRows)
	}
	for {
		if err := ctx.Err(); err != nil {
			res.More = true
			return res, err
		}
		deleted, more, err := sz.trimAuditBySize(ctx, maxRows, nowMS)
		res.SizeDeleted += int64(deleted)
		if err != nil {
			return res, err
		}
		if !more {
			break
		}
		if !withinBudget() {
			res.More = true
			break
		}
		runtime.Gosched()
	}
	if after, err := sz.auditTableStats(ctx); err == nil {
		r := after.rows
		res.Rows = &r
		res.NearLimit = after.rows >= warnRows
		if after.oldestAt > 0 {
			oldest := after.oldestAt
			res.OldestAt = &oldest
		}
		if after.lastSizeTrimAt > 0 {
			last := after.lastSizeTrimAt
			res.LastSizeTrimAt = &last
		}
	}
	return res, nil
}

// trimAuditBySize deletes one full batch (up to auditPruneBatch rows) from the
// oldest end of audit_events when row count (max_id - min_id + 1) exceeds
// maxRows, appending an audit.trim_size anchor in the same write transaction.
func (m mainAuditStorage) trimAuditBySize(ctx context.Context, maxRows, now int64) (int, bool, error) {
	if maxRows <= 0 {
		return 0, false, fmt.Errorf("invalid max audit rows %d", maxRows)
	}
	cut, more, err := chooseAuditSizeCut(m.s.reader().WithContext(ctx), maxRows, auditPruneBatch)
	if err != nil {
		return 0, false, fmt.Errorf("choose audit events to size-trim: %w", err)
	}
	if cut.last == 0 {
		return 0, false, nil
	}
	var deleted int
	err = m.s.auditWriteTx(ctx, func(tx *gorm.DB) error {
		deleted, err = m.s.cutAuditRowsWithAction(tx, cut, now, auditlog.ActionTrimSize)
		return err
	})
	if err != nil {
		return 0, false, fmt.Errorf("size-trim audit events: %w", err)
	}
	return deleted, more || deleted == 0, nil
}

// chooseAuditSizeCut picks a full batch of oldest rows when max_id-min_id+1
// exceeds maxRows, never deleting the chain head.
func chooseAuditSizeCut(db *gorm.DB, maxRows int64, batch int) (auditCut, bool, error) {
	head, err := readAuditHead(db)
	if err != nil || head.ID <= 1 {
		return auditCut{}, false, err
	}
	var oldest []AuditEvent
	if err := acrossTenants(db).auditEvents().Select(auditIDColumn).Where("id > 0").Order("audit_events.id").Limit(1).Find(&oldest).Error; err != nil || len(oldest) == 0 || oldest[0].ID == 0 {
		return auditCut{}, false, err
	}
	rows := int64(head.ID - oldest[0].ID + 1)
	if rows <= maxRows || oldest[0].ID >= head.ID {
		return auditCut{}, false, nil
	}
	var targets []AuditEvent
	if err := acrossTenants(db).auditEvents().Select(auditIDColumn).Where("id > 0 AND id < ?", head.ID).Order("audit_events.id").Limit(batch).Find(&targets).Error; err != nil || len(targets) == 0 {
		return auditCut{}, false, err
	}
	lastID := targets[len(targets)-1].ID
	// Deleting through lastID and appending 1 anchor leaves head.ID+1 - (lastID+1) + 1 = head.ID - lastID + 1 rows.
	remaining := int64(head.ID-lastID) + 1
	return auditCut{last: lastID}, remaining > maxRows, nil
}

// auditTableStats computes row count, estimated byte size and latest size-trim
// time on the read pool without a full table scan.
func (m mainAuditStorage) auditTableStats(ctx context.Context) (auditTableStats, error) {
	var stats auditTableStats
	err := m.s.reader().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		events := acrossTenants(tx).auditEvents().Session(&gorm.Session{})
		var oldest []AuditEvent
		if err := events.Select(auditIDColumn, auditAtColumn).Where("id > 0").Order("audit_events.id ASC").Limit(1).Find(&oldest).Error; err != nil {
			return err
		}
		if len(oldest) == 0 || oldest[0].ID == 0 {
			return nil
		}
		stats.oldestAt = oldest[0].At
		var newest []AuditEvent
		if err := events.Select(auditIDColumn).Where("id > 0").Order("audit_events.id DESC").Limit(1).Find(&newest).Error; err != nil {
			return err
		}
		if len(newest) == 0 || newest[0].ID < oldest[0].ID {
			return nil
		}
		stats.rows = int64(newest[0].ID-oldest[0].ID) + 1

		sample, err := readAuditRows(events.Where("id > 0").Order("audit_events.id DESC").Limit(auditAvgSampleRows))
		if err != nil {
			return err
		}
		if len(sample) > 0 {
			var total int64
			for i := range sample {
				total += estimatedAuditRowBytes(&sample[i].AuditEvent)
			}
			avg := total / int64(len(sample))
			stats.estimatedBytes = stats.rows * avg
		}

		t := m.s.InTenant(DefaultTenantID)
		var trims []AuditEvent
		if err := t.auditEvents(t.mark(tx)).Clauses(auditIndex("idx_audit_events_tenant_action_at")).
			Select(auditAtColumn).
			Where("action = ?", auditlog.ActionTrimSize).
			Order("audit_events.at DESC, audit_events.id DESC").
			Limit(1).Find(&trims).Error; err != nil {
			return err
		}
		if len(trims) > 0 {
			stats.lastSizeTrimAt = trims[0].At
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true})
	return stats, err
}

func estimatedAuditRowBytes(row *AuditEvent) int64 {
	payload := int64(auditRowPayloadFixedSize + len(row.ActorKind) + len(row.ActorName) + len(row.Action) + len(row.Result) + len(row.AnchorHash))
	for _, p := range []*string{row.OnBehalfOf, row.ObjectKind, row.ObjectID, row.ObjectName, row.Code, row.RequestID, row.ClientAddr, row.PeerAddr, row.CredentialRef} {
		if p != nil {
			payload += int64(len(*p))
		}
	}
	return (payload*auditEstimatedBytesNum)/auditEstimatedBytesDen + auditEstimatedRowFixed
}
