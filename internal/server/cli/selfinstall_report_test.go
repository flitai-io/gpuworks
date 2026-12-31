package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/selfinstall"
)

func TestEmptyColdBackupFlagIsRefused(t *testing.T) {
	if err := installCommand(context.Background(), []string{"--cold-backup="}, Options{}); err == nil || !strings.Contains(err.Error(), "--cold-backup needs a path") {
		t.Fatalf("installCommand(--cold-backup=) = %v, want --cold-backup needs a path", err)
	}
	if err := upgradeCommand(context.Background(), []string{"--cold-backup="}, Options{}); err == nil || !strings.Contains(err.Error(), "--cold-backup needs a path") {
		t.Fatalf("upgradeCommand(--cold-backup=) = %v, want --cold-backup needs a path", err)
	}
}

func TestUsageIncludesSnapshotSQLite(t *testing.T) {
	var out bytes.Buffer
	usageTo(&out, nil)
	if !strings.Contains(out.String(), "gpuworks snapshot-sqlite") {
		t.Fatalf("usage missing gpuworks snapshot-sqlite:\n%s", out.String())
	}
}

func TestPrintReportsIncludeDowntimeAndColdBackup(t *testing.T) {
	stoppedAt := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

	t.Run("install report with prior stop and cold backup", func(t *testing.T) {
		var out bytes.Buffer
		io := &selfinstall.IO{Out: &out, Err: &out}
		printInstallReport(io, selfinstall.InstallReport{
			ReleaseID:    "v26.13.0",
			URL:          "http://127.0.0.1:8800",
			Mode:         selfinstall.ModeSystemd,
			ServiceUser:  "gpuworks",
			AdminUser:    "admin",
			Layout:       selfinstall.NewLayout("/opt/gpuworks/server", "", ""),
			ColdBackup:   "/root/pre-switch.tgz",
			StoppedAt:    stoppedAt,
			StoppedPrior: true,
			Downtime:     3*time.Minute + 15*time.Second,
		})
		got := out.String()
		for _, want := range []string{
			"cold backup /root/pre-switch.tgz",
			"downtime    3m15s (stopped since 2026-12-28T10:00:00Z, before this command)",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("install report missing %q:\n%s", want, got)
			}
		}
	})

	t.Run("upgrade report with measured downtime and cold backup", func(t *testing.T) {
		var out bytes.Buffer
		io := &selfinstall.IO{Out: &out, Err: &out}
		printUpgradeReport(io, selfinstall.UpgradeReport{
			From:       "v26.12.0",
			To:         "v26.13.0",
			Backup:     "/opt/gpuworks/server/backups/v26.12.0.tar.gz",
			ColdBackup: "/root/pre-upgrade.tgz",
			StoppedAt:  stoppedAt,
			Downtime:   12*time.Second + 340*time.Millisecond,
		})
		got := out.String()
		for _, want := range []string{
			"cold backup /root/pre-upgrade.tgz",
			"downtime    12.3s (stopped 2026-12-28T10:00:00Z)",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("upgrade report missing %q:\n%s", want, got)
			}
		}
	})
}
