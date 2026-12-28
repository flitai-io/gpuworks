package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// TestMeasureAuditEventRowBytes measures bytes per row on the real
// audit_events schema (table + all 9 indexes) for both realistic management
// writes and worst-case long-text rows (ADR 0104 decision 8).
func TestMeasureAuditEventRowBytes(t *testing.T) {
	measure := func(name string, n int, makeEvent func(i int) auditlog.Event) float64 {
		path := filepath.Join(t.TempDir(), name+".db")
		s, err := OpenWith(path, bus.New(), OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error; err != nil {
			t.Fatal(err)
		}
		baseBytes := sqliteUsedBytes(t, s)
		const batch = 200
		for off := 0; off < n; off += batch {
			size := min(batch, n-off)
			events := make([]auditlog.Event, size)
			for j := range size {
				events[j] = makeEvent(off + j)
			}
			if err := (mainAuditStorage{s}).Append(t.Context(), events); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error; err != nil {
			t.Fatal(err)
		}
		afterBytes := sqliteUsedBytes(t, s)
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		delta := afterBytes - baseBytes
		bpr := float64(delta) / float64(n)
		t.Logf("%s: n=%d base=%d after=%d file=%d delta=%d bytes/row=%.1f",
			name, n, baseBytes, afterBytes, fi.Size(), delta, bpr)
		return bpr
	}

	baseAt := int64(1766000000000)
	realisticBPR := measure("realistic", 1000, func(i int) auditlog.Event {
		e := auditlog.Event{
			At:            baseAt + int64(i)*1000,
			TenantID:      uint(1 + i%5),
			ActorKind:     auditlog.ActorSession,
			ActorUserID:   uint(1 + i%40),
			ActorName:     fmt.Sprintf("operator-%02d", i%40),
			Action:        "deployments.update",
			ObjectKind:    "deployment",
			ObjectID:      fmt.Sprintf("%d", 1000+i%500),
			ObjectName:    fmt.Sprintf("qwen3-32b-prod-%03d", i%200),
			Result:        auditlog.ResultOK,
			RequestID:     fmt.Sprintf("r1a2b3c4d-%06d", i+1),
			ClientAddr:    fmt.Sprintf("10.24.%d.%d", (i/250)%255, 1+i%250),
			CredentialRef: fmt.Sprintf("s:%012x", i%100),
		}
		if i%10 == 0 {
			e.Result = auditlog.ResultRefused
			e.Code = "ACTION_NOT_ALLOWED"
			e.PeerAddr = "10.0.0.10"
		}
		return e
	})

	longBPR := measure("long_text", 400, func(i int) auditlog.Event {
		return auditlog.Event{
			At:            baseAt + int64(i)*1000,
			TenantID:      uint(1 + i%5),
			ActorKind:     auditlog.ActorSession,
			ActorUserID:   uint(1 + i%40),
			ActorName:     strings.Repeat("a", 240) + fmt.Sprintf("-%06d", i),
			OnBehalfOf:    strings.Repeat("b", 60),
			Action:        "ext." + strings.Repeat("c", 120),
			ObjectKind:    "ext." + strings.Repeat("d", 120),
			ObjectID:      strings.Repeat("e", 120) + fmt.Sprintf("%08d", i),
			ObjectName:    strings.Repeat("f", 240) + fmt.Sprintf("-%06d", i),
			Result:        auditlog.ResultRefused,
			Code:          strings.Repeat("G", 64),
			RequestID:     strings.Repeat("h", 118) + fmt.Sprintf("-%09d", i),
			ClientAddr:    "2001:0db8:85a3:0000:0000:8a2e:0370:7334",
			PeerAddr:      "2001:0db8:85a3:0000:0000:8a2e:0370:0001",
			CredentialRef: "gw-" + strings.Repeat("k", 61),
		}
	})

	if realisticBPR <= 0 || longBPR <= realisticBPR {
		t.Fatalf("unexpected measurements: realistic=%.1f long=%.1f", realisticBPR, longBPR)
	}
	// Chosen constants must keep realistic workload well under 1 GiB.
	const maxOffline = 1 << 30
	if int64(float64(AuditMaxRows)*realisticBPR) >= maxOffline/2 {
		t.Fatalf("AuditMaxRows=%d at %.1f B/row exceeds half of 1 GiB cap", AuditMaxRows, realisticBPR)
	}
	if AuditWarnRows <= 0 || AuditWarnRows >= AuditMaxRows {
		t.Fatalf("invalid warn/max rows: warn=%d max=%d", AuditWarnRows, AuditMaxRows)
	}
}

func sqliteUsedBytes(t *testing.T, s *Store) int64 {
	t.Helper()
	var pages, pageSize, freelist int64
	if err := s.db.Raw("PRAGMA page_count").Scan(&pages).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Raw("PRAGMA page_size").Scan(&pageSize).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Raw("PRAGMA freelist_count").Scan(&freelist).Error; err != nil {
		t.Fatal(err)
	}
	return (pages - freelist) * pageSize
}

func TestSetAuditRetentionDaysAndNoOp(t *testing.T) {
	s := newAuditStore(t)
	defer func() { _ = s.Close() }()

	if days, err := s.AuditRetentionDays(); err != nil || days != AuditRetentionDefaultDays {
		t.Fatalf("default days = %d, %v; want %d", days, err, AuditRetentionDefaultDays)
	}
	// Community SettingDataRetention must remain completely untouched.
	origDR := DefaultDataRetention(72*time.Hour, "UTC")
	if err := s.SetDataRetention(origDR); err != nil {
		t.Fatal(err)
	}

	a := testAudit()
	for _, bad := range []int{0, -1, 29, 1826} {
		if _, _, _, err := s.SetAuditRetentionDays(t.Context(), a, bad); refusalCode(err) != messages.ErrorFieldInvalid {
			t.Errorf("SetAuditRetentionDays(%d) = %v, want FIELD_INVALID", bad, err)
		}
	}

	// Setting to current default (180) is a no-op with Mark.Unchanged().
	mark := &AuditMark{}
	a.Mark = mark
	before, after, changed, err := s.SetAuditRetentionDays(t.Context(), a, 180)
	if err != nil || before != 180 || after != 180 || changed || !mark.Unchanged() || mark.Recorded() {
		t.Fatalf("no-op set = %d->%d changed=%v err=%v mark=(%v,%v)", before, after, changed, err, mark.Unchanged(), mark.Recorded())
	}
	if rows := storedAudit(t, s); len(rows) != 0 {
		t.Fatalf("no-op wrote %d events", len(rows))
	}

	// Setting to 90 writes the setting and audit.retention_set in the same tx.
	mark = &AuditMark{}
	a.Mark = mark
	before, after, changed, err = s.SetAuditRetentionDays(t.Context(), a, 90)
	if err != nil || before != 180 || after != 90 || !changed || !mark.Recorded() {
		t.Fatalf("set 90 = %d->%d changed=%v err=%v recorded=%v", before, after, changed, err, mark.Recorded())
	}
	if days, err := s.AuditRetentionDays(); err != nil || days != 90 {
		t.Fatalf("stored days = %d, %v; want 90", days, err)
	}
	rows := storedAudit(t, s)
	if len(rows) != 1 || rows[0].Action != auditlog.ActionRetentionSet || rows[0].Result != auditlog.ResultOK ||
		rows[0].ObjectID == nil || *rows[0].ObjectID != string(SettingAuditRetentionDays) ||
		rows[0].RetentionDaysBefore == nil || *rows[0].RetentionDaysBefore != 180 ||
		rows[0].RetentionDaysAfter == nil || *rows[0].RetentionDaysAfter != 90 {
		t.Fatalf("unexpected retention_set event: %+v", rows)
	}
	if got := s.DataRetention(DefaultDataRetention(24*time.Hour, "UTC")); got != origDR {
		t.Fatalf("SettingDataRetention mutated: got %+v, want %+v", got, origDR)
	}

	// Disabled store refuses SetAuditRetentionDays and AuditRetentionStatus.
	plain := newTestStore(t)
	defer func() { _ = plain.Close() }()
	if _, _, _, err := plain.SetAuditRetentionDays(t.Context(), a, 90); refusalCode(err) != messages.ErrorAuditNotEnabled {
		t.Errorf("disabled SetAuditRetentionDays = %v, want AUDIT_NOT_ENABLED", err)
	}
	if _, err := plain.AuditRetentionStatus(t.Context(), 0, time.Now()); refusalCode(err) != messages.ErrorAuditNotEnabled {
		t.Errorf("disabled AuditRetentionStatus = %v, want AUDIT_NOT_ENABLED", err)
	}
}

func TestAuditSizeTrimAndWarnings(t *testing.T) {
	s := newAuditStore(t)
	defer func() { _ = s.Close() }()
	// Lower thresholds: warn at 220, max at 250.
	s.SetAuditSizeLimits(250, 220)

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	appendN := func(n int, start time.Time) {
		for off := 0; off < n; off += 200 {
			size := min(200, n-off)
			batch := make([]auditlog.Event, size)
			for j := range size {
				batch[j] = auditEventAt(1, fmt.Sprintf("item-%d", off+j), start.Add(time.Duration(off+j)*time.Second).UnixMilli())
			}
			if err := (mainAuditStorage{s}).Append(t.Context(), batch); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 1) Cross warn (225 rows) without exceeding max (250): warning only, 0 deleted.
	appendN(225, now.Add(-10*24*time.Hour))
	status, err := s.AuditRetentionStatus(t.Context(), 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if status.Rows == nil || *status.Rows != 225 || status.LimitRows == nil || *status.LimitRows != 250 ||
		status.EstimatedBytes == nil || *status.EstimatedBytes <= 0 {
		t.Fatalf("unexpected stats: %+v", status)
	}
	if len(status.Warnings) != 1 || status.Warnings[0].Code != messages.ErrorAuditSizeNearLimit {
		t.Fatalf("warnings at 225 rows = %+v, want AUDIT_SIZE_NEAR_LIMIT only", status.Warnings)
	}
	res, err := s.TrimAuditEvents(t.Context(), now, false, time.Minute, nil)
	if err != nil || res.AgeDeleted != 0 || res.SizeDeleted != 0 || !res.NearLimit {
		t.Fatalf("trim at 225 rows = %+v, %v", res, err)
	}

	// 2) Exceed max by 1 (251 rows): onBeforeSizeTrim fires before deleting;
	// deletes a full 200-row batch leaving 52 rows (250 - 198) + audit.trim_size anchor.
	appendN(26, now.Add(-5*24*time.Hour))
	var preTrimRows, preTrimLimit int64
	res, err = s.TrimAuditEvents(t.Context(), now, true, time.Minute, func(rows, limit int64) {
		preTrimRows, preTrimLimit = rows, limit
	})
	if err != nil {
		t.Fatal(err)
	}
	if preTrimRows != 251 || preTrimLimit != 250 {
		t.Errorf("onBeforeSizeTrim = (%d, %d), want (251, 250)", preTrimRows, preTrimLimit)
	}
	if res.SizeDeleted != 200 || res.Rows == nil || *res.Rows != 52 {
		t.Fatalf("size trim = %+v, want 200 deleted and 52 remaining", res)
	}
	// Verify chain from start anchor passes.
	check, err := s.VerifyAuditChain(t.Context(), nil, 0)
	if err != nil || !check.Done || len(check.Breaks) != 0 || len(check.FailedAnchors) != 0 ||
		check.StartAnchorAction != auditlog.ActionTrimSize || check.StartAnchorLeft != 52 {
		t.Fatalf("verify after size trim = %+v, %v", check, err)
	}

	// Status shows AUDIT_TRIMMED_EARLY (and AUDIT_TRIM_PAUSED when clockJump > 0).
	status, err = s.AuditRetentionStatus(t.Context(), 5400, now)
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]map[string]any{}
	for _, w := range status.Warnings {
		codes[w.Code] = w.Params
	}
	if codes[messages.ErrorAuditTrimPaused]["clock_jump_seconds"] != int64(5400) {
		t.Errorf("missing/wrong AUDIT_TRIM_PAUSED: %+v", status.Warnings)
	}
	early := codes[messages.ErrorAuditTrimmedEarly]
	if early == nil || early["retention_days"] != 180 || early["kept_days"] != int64(9) || early["last_trim_at"] != now.UnixMilli() {
		t.Errorf("wrong AUDIT_TRIMMED_EARLY: %+v", early)
	}
	// After retention_days pass since last_trim_at, AUDIT_TRIMMED_EARLY disappears.
	later, err := s.AuditRetentionStatus(t.Context(), 0, now.Add(181*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range later.Warnings {
		if w.Code == messages.ErrorAuditTrimmedEarly {
			t.Errorf("AUDIT_TRIMMED_EARLY still shown after retention window: %+v", w)
		}
	}

	// 3) Tamper with a row in the next size-trimmed batch: anchor records failed + AUDIT_CHAIN_BROKEN.
	appendN(210, now.Add(-1*24*time.Hour))
	if err := s.db.Exec("UPDATE audit_events SET object_name = 'tampered' WHERE id = 205").Error; err != nil {
		t.Fatal(err)
	}
	res, err = s.TrimAuditEvents(t.Context(), now, true, time.Minute, nil)
	if err != nil || res.SizeDeleted != 200 {
		t.Fatalf("size trim over tampered row = %+v, %v", res, err)
	}
	check, err = s.VerifyAuditChain(t.Context(), nil, 0)
	if err != nil || !check.Done || len(check.Breaks) != 0 || len(check.FailedAnchors) != 1 {
		t.Fatalf("verify after tampered size trim = %+v, %v", check, err)
	}
}

func TestAuditRetentionStatusWithoutTrimBySize(t *testing.T) {
	mem := &auditlogtest.Memory{}
	s, err := OpenWith(memdb.DSN(t, "no-trim-size"), bus.New(), OpenOptions{Audit: true, AuditStorage: mem})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := mem.Append(t.Context(), []auditlog.Event{auditEventAt(1, "a", at.UnixMilli())}); err != nil {
		t.Fatal(err)
	}
	status, err := s.AuditRetentionStatus(t.Context(), 4000, at.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if status.Rows != nil || status.LimitRows != nil || status.EstimatedBytes != nil {
		t.Fatalf("storage without TrimBySize must leave row/limit/bytes nil, got %+v", status)
	}
	if status.OldestAt == nil || *status.OldestAt != at.UnixMilli() {
		t.Fatalf("oldest_at = %v, want %d", status.OldestAt, at.UnixMilli())
	}
	if len(status.Warnings) != 1 || status.Warnings[0].Code != messages.ErrorAuditTrimPaused {
		t.Fatalf("warnings = %+v, want AUDIT_TRIM_PAUSED only", status.Warnings)
	}
	if _, err := s.ReadAuditChainAfter(t.Context(), 0, 10); refusalCode(err) != messages.ErrorAuditStorageUnsupported {
		t.Errorf("ReadAuditChainAfter without chain = %v, want AUDIT_STORAGE_UNSUPPORTED", err)
	}
}

func TestAuditChainReadAndExportRange(t *testing.T) {
	s := newAuditStore(t)
	defer func() { _ = s.Close() }()

	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	// Reproduce ADR 0104 decision 10's two-row example plus a future-dated row:
	// id 1..4 before 12:00, id 5 at 12:00:00.500, id 6 (late refusal) at 12:00:00.200,
	// id 7 at +3 years (future clock jump), id 8 at 12:00:01.000.
	events := []auditlog.Event{
		auditEventAt(1, "1", base.Add(-4*time.Minute).UnixMilli()),
		auditEventAt(2, "2", base.Add(-3*time.Minute).UnixMilli()),
		auditEventAt(1, "3", base.Add(-2*time.Minute).UnixMilli()),
		auditEventAt(2, "4", base.Add(-1*time.Minute).UnixMilli()),
		auditEventAt(1, "5", base.Add(500*time.Millisecond).UnixMilli()),
		auditEventAt(1, "6", base.Add(200*time.Millisecond).UnixMilli()),
		auditEventAt(1, "7", base.Add(3*365*24*time.Hour).UnixMilli()),
		auditEventAt(2, "8", base.Add(time.Second).UnixMilli()),
	}
	if err := (mainAuditStorage{s}).Append(t.Context(), events); err != nil {
		t.Fatal(err)
	}

	// Cross-tenant ascending read by id.
	page1, err := s.ReadAuditChainAfter(t.Context(), 0, 3)
	if err != nil || len(page1) != 3 || page1[0].ID != 1 || page1[2].ID != 3 {
		t.Fatalf("page1 = %+v, %v", page1, err)
	}
	page2, err := s.ReadAuditChainAfter(t.Context(), 3, 10)
	if err != nil || len(page2) != 5 || page2[0].ID != 4 || page2[4].ID != 8 {
		t.Fatalf("page2 = %+v, %v", page2, err)
	}

	now := base.Add(2 * time.Second)
	// from = 12:00:00.000 -> boundary is id 6 (omits id 5); to = 0 -> after head (9), includes id 7 & 8!
	fromID, toID, err := s.ResolveAuditExportRange(t.Context(), base.UnixMilli(), 0, now)
	if err != nil || fromID != 6 || toID != 9 {
		t.Fatalf("from=12:00:00.000 range = [%d, %d), %v; want [6, 9)", fromID, toID, err)
	}
	// to = 12:00:00.400 -> boundary is id 5 (omits id 6)!
	fromID, toID, err = s.ResolveAuditExportRange(t.Context(), 0, base.Add(400*time.Millisecond).UnixMilli(), now)
	if err != nil || fromID != 1 || toID != 5 {
		t.Fatalf("to=12:00:00.400 range = [%d, %d), %v; want [1, 5)", fromID, toID, err)
	}
	// to = now -> future-dated id 7 (> now+1h) must NOT become boundary, so toID = 9 (head+1)!
	fromID, toID, err = s.ResolveAuditExportRange(t.Context(), 0, now.UnixMilli(), now)
	if err != nil || fromID != 1 || toID != 9 {
		t.Fatalf("to=now with future row = [%d, %d), %v; want [1, 9)", fromID, toID, err)
	}
}

func TestAuditRetentionAndExportExplainQueryPlan(t *testing.T) {
	s := newAuditStore(t)
	defer func() { _ = s.Close() }()

	queries := map[string]struct {
		sql  string
		args []any
	}{
		"min_id":            {"SELECT id, at FROM audit_events WHERE id > 0 ORDER BY id ASC LIMIT 1", nil},
		"max_id":            {"SELECT id FROM audit_events WHERE id > 0 ORDER BY id DESC LIMIT 1", nil},
		"recent_sample":     {"SELECT id FROM audit_events WHERE id > 0 ORDER BY id DESC LIMIT 200", nil},
		"last_trim_size":    {"SELECT at FROM audit_events INDEXED BY idx_audit_events_tenant_action_at WHERE tenant_id = ? AND action = ? ORDER BY at DESC, id DESC LIMIT 1", []any{1, auditlog.ActionTrimSize}},
		"size_cut_targets":  {"SELECT id FROM audit_events WHERE id > 0 AND id < ? ORDER BY id ASC LIMIT 200", []any{1000}},
		"chain_after":       {"SELECT id FROM audit_events WHERE id > ? ORDER BY id ASC LIMIT 200", []any{10}},
		"export_boundary":   {"SELECT id FROM audit_events INDEXED BY idx_audit_events_at WHERE at >= ? AND at <= ? ORDER BY at ASC, id ASC LIMIT 1", []any{1000, 2000}},
		"export_chain_page": {"SELECT id FROM audit_events WHERE id >= ? AND id < ? ORDER BY id ASC LIMIT 200", []any{1, 500}},
	}
	for name, q := range queries {
		var rows []struct {
			Detail string `gorm:"column:detail"`
		}
		if err := s.reader().Raw("EXPLAIN QUERY PLAN "+q.sql, q.args...).Scan(&rows).Error; err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var plan strings.Builder
		for _, r := range rows {
			plan.WriteString(r.Detail)
			plan.WriteByte('\n')
		}
		text := plan.String()
		if strings.Contains(text, "USE TEMP B-TREE") {
			t.Errorf("%s uses temp B-tree:\n%s", name, text)
		}
		if strings.Contains(text, "SCAN audit_events") && !strings.Contains(text, "SEARCH") && !strings.Contains(text, "USING INTEGER PRIMARY KEY") {
			t.Errorf("%s scans full table:\n%s", name, text)
		}
	}
}
