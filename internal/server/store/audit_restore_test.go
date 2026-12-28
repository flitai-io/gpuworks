package store

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

func TestAuditRestoreMarkerLifecycle(t *testing.T) {
	t.Run("restored audited DB records audit.restore and removes marker", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "gpuworks.db")
		s, err := OpenWith(dbPath, bus.New(), OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := (mainAuditStorage{s}).Append(t.Context(), []auditlog.Event{
			auditEventAt(1, "ev1", time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()),
			auditEventAt(1, "ev2", time.Date(2026, 12, 20, 10, 1, 0, 0, time.UTC).UnixMilli()),
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}

		if err := WriteAuditRestoreMarker(dir); err != nil {
			t.Fatal(err)
		}
		markerPath := filepath.Join(dir, AuditRestoreMarkerFile)

		// Refused open (AUDIT_REQUIRED) must NOT touch the marker.
		if _, err := OpenWith(dbPath, bus.New(), OpenOptions{Audit: false}); refusalCode(err) != messages.ErrorAuditRequired {
			t.Fatalf("non-audit open = %v, want AUDIT_REQUIRED", err)
		}
		if _, err := os.Stat(markerPath); err != nil {
			t.Fatalf("refused open removed marker: %v", err)
		}

		// Read-only open (OpenMaintenanceRead) must NOT touch the marker.
		ro, err := OpenMaintenanceRead(t.Context(), dbPath, OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := ro.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(markerPath); err != nil {
			t.Fatalf("read-only open removed marker: %v", err)
		}

		// First audited write open appends audit.restore targeting row 2 and deletes marker.
		s, err = OpenWith(dbPath, bus.New(), OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
			t.Fatalf("marker still present after audited open: %v", err)
		}
		rows := storedAudit(t, s)
		if len(rows) != 3 {
			t.Fatalf("got %d rows, want 3", len(rows))
		}
		last := rows[2]
		if last.Action != auditlog.ActionRestore || last.ActorKind != auditlog.ActorSystem ||
			last.ActorName != AuditSourceRestore || last.Result != auditlog.ResultOK ||
			last.ObjectKind == nil || *last.ObjectKind != auditObjectEvent ||
			last.ObjectID == nil || *last.ObjectID != "2" {
			t.Fatalf("unexpected audit.restore row: %+v", last)
		}
		chk, err := s.VerifyAuditChain(t.Context(), nil, 0)
		if err != nil || !chk.Done || len(chk.Breaks) != 0 {
			t.Fatalf("chain verify after restore = %+v, %v", chk, err)
		}
	})

	t.Run("crash between commit and unlink is idempotent", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "gpuworks.db")
		s, err := OpenWith(dbPath, bus.New(), OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := (mainAuditStorage{s}).Append(t.Context(), []auditlog.Event{
			auditEventAt(1, "ev1", time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()),
		}); err != nil {
			t.Fatal(err)
		}
		head, err := readAuditHead(s.db)
		if err != nil {
			t.Fatal(err)
		}
		// Simulate crash after audit.restore committed and head was recorded in marker, before unlink.
		if err := s.auditWriteTx(t.Context(), func(tx *gorm.DB) error {
			return s.appendAuditRestoreRow(tx, time.Now().UTC())
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(auditRestoreMarker{
			Version: 1, HeadRecorded: true, HeadID: head.ID, HeadHash: hex.EncodeToString(head.Hash),
		})
		markerPath := filepath.Join(dir, AuditRestoreMarkerFile)
		if err := os.WriteFile(markerPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}

		// Reopening must see row 2 is already our audit.restore, remove marker, and NOT duplicate.
		s, err = OpenWith(dbPath, bus.New(), OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
			t.Fatalf("marker not removed on idempotent recovery: %v", err)
		}
		if rows := storedAudit(t, s); len(rows) != 2 {
			t.Fatalf("got %d rows, want 2 (no duplicate audit.restore)", len(rows))
		}
	})

	t.Run("rollback to pre-audit DB deletes marker without appending audit.restore", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "gpuworks.db")
		// Pre-audit DB (no audit marker).
		plain, err := OpenWith(dbPath, bus.New(), OpenOptions{Audit: false})
		if err != nil {
			t.Fatal(err)
		}
		if err := plain.Close(); err != nil {
			t.Fatal(err)
		}
		if err := WriteAuditRestoreMarker(dir); err != nil {
			t.Fatal(err)
		}
		markerPath := filepath.Join(dir, AuditRestoreMarkerFile)

		// Opening with an audit-enabled build migrates audit_events, deletes marker, writes 0 audit.restore rows.
		s, err := OpenWith(dbPath, bus.New(), OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
			t.Fatalf("marker not deleted for pre-audit DB: %v", err)
		}
		if rows := storedAudit(t, s); len(rows) != 0 {
			t.Fatalf("pre-audit rollback unexpectedly wrote %d audit events: %+v", len(rows), rows)
		}
	})

	t.Run("empty audited table records audit.restore with no object", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "gpuworks.db")
		s, err := OpenWith(dbPath, bus.New(), OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if err := WriteAuditRestoreMarker(dir); err != nil {
			t.Fatal(err)
		}
		s, err = OpenWith(dbPath, bus.New(), OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		rows := storedAudit(t, s)
		if len(rows) != 1 || rows[0].Action != auditlog.ActionRestore || rows[0].ObjectKind != nil || rows[0].ObjectID != nil {
			t.Fatalf("unexpected empty-table audit.restore row: %+v", rows)
		}
	})
}

func TestOpenMaintenanceReadSQLite(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "gpuworks.db")
	live, err := OpenWith(dbPath, bus.New(), OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close() }()
	if err := (mainAuditStorage{live}).Append(t.Context(), []auditlog.Event{
		auditEventAt(1, "live1", time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).UnixMilli()),
	}); err != nil {
		t.Fatal(err)
	}

	// Works while live WAL store is running.
	ro, err := OpenMaintenanceRead(t.Context(), dbPath, OpenOptions{Audit: true})
	if err != nil {
		t.Fatalf("OpenMaintenanceRead while running: %v", err)
	}
	chk, err := ro.VerifyAuditChain(t.Context(), nil, 0)
	if err != nil || !chk.Done || chk.Checked != 1 || len(chk.Breaks) != 0 {
		t.Fatalf("VerifyAuditChain on live WAL = %+v, %v", chk, err)
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}

	// Refuses non-audit build with AUDIT_REQUIRED.
	if _, err := OpenMaintenanceRead(t.Context(), dbPath, OpenOptions{Audit: false}); refusalCode(err) != messages.ErrorAuditRequired {
		t.Errorf("non-audit build = %v, want AUDIT_REQUIRED", err)
	}

	// Refuses too-new audit marker with PLUGIN_STATE_TOO_NEW.
	if err := live.db.Exec("UPDATE plugin_markers SET version = ? WHERE name = ?", AuditMarkerVersion+1, AuditMarker).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := OpenMaintenanceRead(t.Context(), dbPath, OpenOptions{Audit: true}); refusalCode(err) != extapi.ErrorStateTooNew {
		t.Errorf("too-new marker = %v, want PLUGIN_STATE_TOO_NEW", err)
	}

	// Plain DB without audit marker returns AUDIT_NOT_ENABLED.
	plainPath := filepath.Join(t.TempDir(), "plain.db")
	plain, err := OpenWith(plainPath, bus.New(), OpenOptions{Audit: false})
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenMaintenanceRead(t.Context(), plainPath, OpenOptions{Audit: true}); refusalCode(err) != messages.ErrorAuditNotEnabled {
		t.Errorf("no audit marker = %v, want AUDIT_NOT_ENABLED", err)
	}
}
