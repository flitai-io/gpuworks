package selfinstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestRestoreBackupWritesAuditRestoreMarker verifies that restoreBackup writes
// and fsyncs .audit-restore-pending in DataDir before touching database files,
// even if the restore crashes mid-way (ADR 0104 decision 9).
func TestRestoreBackupWritesAuditRestoreMarker(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v26.12.0")
	archive, err := h.installer.createBackup(context.Background(), "v26.12.0")
	if err != nil {
		t.Fatal(err)
	}
	markerPath := filepath.Join(h.layout.DataDir, auditRestoreMarkerName)

	// 1) Normal restore writes marker.
	if err := h.installer.restoreBackup(archive); err != nil {
		t.Fatalf("restoreBackup: %v", err)
	}
	raw, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("missing audit restore marker after restore: %v", err)
	}
	if string(raw) != "{\"version\":1}\n" {
		t.Fatalf("marker content = %q, want {\"version\":1}\\n", raw)
	}

	// 2) Interrupted restore after data step still leaves the marker intact.
	_ = os.Remove(markerPath)
	restoreCrash = func(step string) error {
		if step == stepData {
			return errors.New("killed at data")
		}
		return nil
	}
	defer func() { restoreCrash = nil }()
	if err := h.installer.restoreBackup(archive); err == nil {
		t.Fatal("expected crash error")
	}
	if _, err := os.Stat(markerPath); err != nil {
		t.Fatalf("marker missing after interrupted restore: %v", err)
	}
}
