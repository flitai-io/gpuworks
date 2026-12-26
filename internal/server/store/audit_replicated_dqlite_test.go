//go:build linux && dqlite

package store

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The audited writes on the real replicated database (without audit enabled).
//
//	go test -tags dqlite ./internal/server/store -count=1 -run '^TestAuditedWritesOnDqlite$'
func TestAuditedWritesOnDqlite(t *testing.T) {
	ctx := dqliteTestContext(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := OpenRuntimeWith(ctx, filepath.Join(dir, "gpuworks.db"), bus.New(), OpenOptions{Backend: ReplicatedBackend()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	verifyAuditedWritesWithoutAudit(t, st)
}

// TestAuditEventsFullLifecycleOnDqlite exercises real dqlite with Audit: true:
// transactional audited writes, retention set, size trimming with anchor,
// chained ascending read, export range, online verify, offline read-only
// maintenance open, AUDIT_REQUIRED refusal on non-audit open, and single-node
// restore marker idempotency.
func TestAuditEventsFullLifecycleOnDqlite(t *testing.T) {
	ctx := dqliteTestContext(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "gpuworks.db")
	st, err := OpenRuntimeWith(ctx, dbPath, bus.New(), OpenOptions{Backend: ReplicatedBackend(), Audit: true})
	if err != nil {
		t.Fatal(err)
	}

	// 1) Audited management write + retention set on real dqlite.
	a := testAudit()
	if err := st.CreatePriorityClass(a, &PriorityClass{Name: "gold", Value: 30}); err != nil {
		t.Fatalf("CreatePriorityClass: %v", err)
	}
	if _, _, changed, err := st.SetAuditRetentionDays(ctx, a, 90); err != nil || !changed {
		t.Fatalf("SetAuditRetentionDays: changed=%v err=%v", changed, err)
	}

	// 2) Size trim on real dqlite (lower cap to 220, append 225 rows -> trims 200).
	st.SetAuditSizeLimits(220, 200)
	now := time.Now().UTC()
	for off := 0; off < 225; off += 200 {
		size := min(200, 225-off)
		batch := make([]auditlog.Event, size)
		for j := range size {
			batch[j] = auditEventAt(1, fmt.Sprintf("dq-%d", off+j), now.Add(-time.Duration(225-off-j)*time.Second).UnixMilli())
		}
		if err := (mainAuditStorage{st}).Append(ctx, batch); err != nil {
			t.Fatalf("Append batch: %v", err)
		}
	}
	res, err := st.TrimAuditEvents(ctx, now, true, time.Minute, nil)
	if err != nil || res.SizeDeleted != 200 {
		t.Fatalf("TrimAuditEvents on dqlite = %+v, %v", res, err)
	}

	// 3) Verify chain, retention status, chained read and export range on real dqlite.
	chk, err := st.VerifyAuditChain(ctx, nil, 0)
	if err != nil || !chk.Done || len(chk.Breaks) != 0 || chk.StartAnchorAction != auditlog.ActionTrimSize {
		t.Fatalf("VerifyAuditChain on dqlite = %+v, %v", chk, err)
	}
	status, err := st.AuditRetentionStatus(ctx, 0, now)
	if err != nil || status.RetentionDays != 90 || status.Rows == nil || *status.Rows != chk.Checked {
		t.Fatalf("AuditRetentionStatus on dqlite = %+v, %v", status, err)
	}
	chainRows, err := st.ReadAuditChainAfter(ctx, 0, 50)
	if err != nil || int64(len(chainRows)) != chk.Checked {
		t.Fatalf("ReadAuditChainAfter on dqlite = %d, %v", len(chainRows), err)
	}
	fromID, toID, err := st.ResolveAuditExportRange(ctx, 0, 0, now)
	if err != nil || toID <= fromID {
		t.Fatalf("ResolveAuditExportRange on dqlite = [%d, %d), %v", fromID, toID, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// 4) Non-audit build refuses dqlite DB with AUDIT_REQUIRED.
	if _, err := OpenRuntimeWith(ctx, dbPath, bus.New(), OpenOptions{Backend: ReplicatedBackend(), Audit: false}); refusalCode(err) != messages.ErrorAuditRequired {
		t.Fatalf("non-audit dqlite open = %v, want AUDIT_REQUIRED", err)
	}

	// 5) Offline read-only maintenance open verifies chain without touching restore marker.
	if err := WriteAuditRestoreMarker(dir); err != nil {
		t.Fatal(err)
	}
	ro, err := OpenMaintenanceRead(ctx, dbPath, OpenOptions{Backend: ReplicatedBackend(), Audit: true})
	if err != nil {
		t.Fatalf("OpenMaintenanceRead on dqlite: %v", err)
	}
	roChk, err := ro.VerifyAuditChain(ctx, nil, 0)
	if err != nil || !roChk.Done || len(roChk.Breaks) != 0 || roChk.Last.ID != chk.Last.ID {
		t.Fatalf("offline dqlite verify = %+v, %v", roChk, err)
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, AuditRestoreMarkerFile)); err != nil {
		t.Fatalf("read-only open removed restore marker: %v", err)
	}

	// 6) Audited maintenance write open processes restore marker and appends audit.restore.
	st2, err := OpenMaintenance(ctx, dbPath, bus.New(), OpenOptions{Backend: ReplicatedBackend(), Audit: true})
	if err != nil {
		t.Fatalf("OpenMaintenance on dqlite: %v", err)
	}
	defer func() { _ = st2.Close() }()
	if _, err := os.Stat(filepath.Join(dir, AuditRestoreMarkerFile)); !os.IsNotExist(err) {
		t.Fatalf("restore marker still exists after dqlite write open: %v", err)
	}
	afterRestore, err := st2.ReadAuditChainAfter(ctx, chk.Last.ID, 10)
	if err != nil || len(afterRestore) != 1 || afterRestore[0].Action != auditlog.ActionRestore {
		t.Fatalf("after restore marker = %+v, %v; want 1 audit.restore", afterRestore, err)
	}
	chk2, err := st2.VerifyAuditChain(ctx, nil, 0)
	if err != nil || !chk2.Done || len(chk2.Breaks) != 0 {
		t.Fatalf("verify after restore on dqlite = %+v, %v", chk2, err)
	}
}

// TestAuditSQLiteToDqliteConversionWithRestoreMarker converts an audited
// SQLite database (with a pending restore marker) to dqlite and verifies the
// chain and audit.restore event on the resulting replicated database.
func TestAuditSQLiteToDqliteConversionWithRestoreMarker(t *testing.T) {
	ctx := dqliteTestContext(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "master.key"), []byte("test-master-secret-for-conversion"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "gpuworks.db")
	sqlStore, err := OpenWith(dbPath, bus.New(), OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := sqlStore.SetAuditRetentionDays(ctx, testAudit(), 60); err != nil {
		t.Fatal(err)
	}
	if err := sqlStore.Close(); err != nil {
		t.Fatal(err)
	}
	if err := WriteAuditRestoreMarker(dir); err != nil {
		t.Fatal(err)
	}

	// Non-audit inspect refuses audited SQLite with AUDIT_REQUIRED.
	if _, err := InspectRuntimeSQLiteWith(dir, false); refusalCode(err) != messages.ErrorAuditRequired {
		t.Fatalf("non-audit inspect = %v, want AUDIT_REQUIRED", err)
	}
	// Audited conversion processes the restore marker and imports cleanly.
	conv, err := ConvertRuntimeSQLiteWith(ctx, dir, OpenOptions{Audit: true})
	if err != nil || conv.Outcome != RuntimeConversionConverted {
		t.Fatalf("ConvertRuntimeSQLiteWith = %+v, %v", conv, err)
	}
	if _, err := os.Stat(filepath.Join(dir, AuditRestoreMarkerFile)); !os.IsNotExist(err) {
		t.Fatalf("restore marker remained after conversion: %v", err)
	}

	// Reopen converted dqlite DB and verify chain has both retention_set and audit.restore.
	st, err := OpenRuntimeWith(ctx, dbPath, bus.New(), OpenOptions{Backend: ReplicatedBackend(), Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	rows, err := st.ReadAuditChainAfter(ctx, 0, 10)
	if err != nil || len(rows) != 2 || rows[0].Action != auditlog.ActionRetentionSet || rows[1].Action != auditlog.ActionRestore {
		t.Fatalf("converted audit rows = %+v, %v", rows, err)
	}
	chk, err := st.VerifyAuditChain(ctx, nil, 0)
	if err != nil || !chk.Done || len(chk.Breaks) != 0 {
		t.Fatalf("verify converted dqlite = %+v, %v", chk, err)
	}
}
