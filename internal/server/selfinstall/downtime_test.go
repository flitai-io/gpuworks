package selfinstall

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestUpgradeRecordsStopTimeAndDowntime(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.offline()
	start := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	h.now = start
	h.run.on = func(cmd Command) {
		if cmd.String() == "sudo systemctl restart gpuworks" {
			h.now = start.Add(12*time.Second + 340*time.Millisecond)
		}
	}
	archive := h.writeArchive("v2.0.0", []byte("new binary"))

	report, err := h.installer.Upgrade(context.Background(), archiveReq(archive))
	if err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	if !report.StoppedAt.Equal(start) {
		t.Fatalf("StoppedAt = %v, want %v", report.StoppedAt, start)
	}
	if report.StoppedPrior {
		t.Fatal("StoppedPrior = true, want false when service was active")
	}
	if want := 12*time.Second + 340*time.Millisecond; report.Downtime != want {
		t.Fatalf("Downtime = %v, want %v", report.Downtime, want)
	}

	entries, err := ReadHistory(h.layout.HistoryPath())
	if err != nil || len(entries) == 0 {
		t.Fatalf("ReadHistory = %+v, %v", entries, err)
	}
	last := entries[len(entries)-1]
	if last.StoppedAt != "2026-12-28T10:00:00Z" {
		t.Fatalf("history StoppedAt = %q, want 2026-12-28T10:00:00Z", last.StoppedAt)
	}
	if last.DowntimeSeconds == nil || *last.DowntimeSeconds != 12.3 {
		t.Fatalf("history DowntimeSeconds = %v, want 12.3", last.DowntimeSeconds)
	}
}

func TestInstallWithStoppedStepsRecordsTrueDowntimeWhenStoppedBeforehandViaStopCommand(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.installSelf("new binary")

	stoppedAt := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	h.now = stoppedAt
	if _, err := h.installer.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// Service is now inactive; operator waits 3 minutes before running install.
	h.run.fail["sudo systemctl is-active --quiet gpuworks"] = errors.New("inactive")
	h.now = stoppedAt.Add(3 * time.Minute)

	step := &recordingStep{
		pending: true,
		onApply: func() { h.now = h.now.Add(15 * time.Second) },
	}
	h.installer.WithServiceStoppedSteps(step)

	req := h.quiet()
	req.Addr, req.AddrSet = "", false
	report, err := h.installer.Install(context.Background(), req)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !report.StoppedPrior {
		t.Fatal("StoppedPrior = false, want true")
	}
	if !report.StoppedAt.Equal(stoppedAt) {
		t.Fatalf("StoppedAt = %v, want %v", report.StoppedAt, stoppedAt)
	}
	if want := 3*time.Minute + 15*time.Second; report.Downtime != want {
		t.Fatalf("Downtime = %v, want %v", report.Downtime, want)
	}

	entries, err := ReadHistory(h.layout.HistoryPath())
	if err != nil {
		t.Fatalf("ReadHistory: %v", err)
	}
	var stopEntry, installEntry *HistoryEntry
	for idx := range entries {
		switch entries[idx].Action {
		case ActionStop:
			stopEntry = &entries[idx]
		case ActionInstall:
			installEntry = &entries[idx]
		}
	}
	if stopEntry == nil || stopEntry.StoppedAt != "2026-12-28T10:00:00Z" {
		t.Fatalf("stop history entry = %+v", stopEntry)
	}
	if installEntry == nil || installEntry.StoppedAt != "2026-12-28T10:00:00Z" {
		t.Fatalf("install history entry = %+v", installEntry)
	}
	if installEntry.DowntimeSeconds == nil || *installEntry.DowntimeSeconds != 195 {
		t.Fatalf("install DowntimeSeconds = %v, want 195", installEntry.DowntimeSeconds)
	}
}

func TestPlainInstallRecordsTrueDowntimeAfterPriorStop(t *testing.T) {
	t.Run("after gpuworks stop", func(t *testing.T) {
		h := newHarness(t, t.TempDir())
		h.writeExistingInstall("v1.0.0")
		h.installSelf("new binary")

		stoppedAt := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
		h.now = stoppedAt
		if _, err := h.installer.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		h.run.fail["sudo systemctl is-active --quiet gpuworks"] = errors.New("inactive")
		h.now = stoppedAt.Add(90 * time.Second)
		h.run.on = func(cmd Command) {
			if cmd.String() == "sudo systemctl restart gpuworks" {
				h.now = h.now.Add(5 * time.Second)
			}
		}

		req := h.quiet()
		req.Addr, req.AddrSet = "", false
		report, err := h.installer.Install(context.Background(), req)
		if err != nil {
			t.Fatalf("Install: %v", err)
		}
		if !report.StoppedPrior || !report.StoppedAt.Equal(stoppedAt) || report.Downtime != 95*time.Second {
			t.Fatalf("report = prior:%v stoppedAt:%v downtime:%v, want prior:true %v 95s",
				report.StoppedPrior, report.StoppedAt, report.Downtime, stoppedAt)
		}
	})

	t.Run("after external systemctl stop", func(t *testing.T) {
		h := newHarness(t, t.TempDir())
		h.writeExistingInstall("v1.0.0")
		h.installSelf("new binary")

		stoppedAt := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
		h.now = stoppedAt.Add(2 * time.Minute)
		h.run.fail["sudo systemctl is-active --quiet gpuworks"] = errors.New("inactive")
		h.run.output["systemctl show -p InactiveEnterTimestamp --value gpuworks"] = "Mon 2026-12-28 10:00:00 UTC\n"
		h.run.on = func(cmd Command) {
			if cmd.String() == "sudo systemctl restart gpuworks" {
				h.now = h.now.Add(10 * time.Second)
			}
		}

		req := h.quiet()
		req.Addr, req.AddrSet = "", false
		report, err := h.installer.Install(context.Background(), req)
		if err != nil {
			t.Fatalf("Install: %v", err)
		}
		if !report.StoppedPrior || !report.StoppedAt.Equal(stoppedAt) || report.Downtime != 2*time.Minute+10*time.Second {
			t.Fatalf("report = prior:%v stoppedAt:%v downtime:%v", report.StoppedPrior, report.StoppedAt, report.Downtime)
		}
	})
}

func TestStopWhenAlreadyStoppedDoesNotAppendDuplicateStop(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.run.fail["sudo systemctl is-active --quiet gpuworks"] = errors.New("inactive")

	if _, err := h.installer.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	entries, err := ReadHistory(h.layout.HistoryPath())
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatalf("ReadHistory: %v", err)
	}
	for _, e := range entries {
		if e.Action == ActionStop {
			t.Fatalf("unexpected ActionStop recorded for already-stopped service: %+v", e)
		}
	}
}

func TestConsoleRollbackDoesNotPoisonFutureDowntime(t *testing.T) {
	h, _ := stageForGuard(t)
	// Simulate maxUpgradeStarts failures triggering automatic console rollback.
	var guard StartGuard
	var err error
	for n := 0; n <= maxUpgradeStarts; n++ {
		guard, err = GuardStart(h.layout, "v2.0.0", ModeSystemd, h.now.Add(time.Duration(n+1)*5*time.Second))
		if err != nil {
			t.Fatalf("GuardStart(%d): %v", n, err)
		}
	}
	if !guard.RolledBack {
		t.Fatalf("expected RolledBack=true, got %+v", guard)
	}
	entries, err := ReadHistory(h.layout.HistoryPath())
	if err != nil || len(entries) == 0 {
		t.Fatalf("ReadHistory = %+v, %v", entries, err)
	}
	last := entries[len(entries)-1]
	if last.DowntimeSeconds == nil {
		t.Fatalf("console rollback history entry missing DowntimeSeconds: %+v", last)
	}
	// Weeks later, operator stops the server via systemctl; priorStoppedAt must
	// use systemd's InactiveEnterTimestamp, not the ancient console rollback.
	laterStop := h.now.Add(14 * 24 * time.Hour)
	now := laterStop.Add(2 * time.Minute)
	h.run.output["systemctl show -p InactiveEnterTimestamp --value gpuworks"] = laterStop.UTC().Format("Mon 2006-01-02 15:04:05 UTC") + "\n"
	svc := h.installer.service(ModeSystemd, DefaultServiceUser, h.installer.unitConfig(DefaultServiceUser, ModeSystemd))
	got, ok := h.installer.priorStoppedAt(context.Background(), svc, now)
	if !ok || !got.Equal(laterStop.UTC().Truncate(time.Second)) {
		t.Fatalf("priorStoppedAt after console rollback = (%v, %v), want (%v, true)", got, ok, laterStop.UTC().Truncate(time.Second))
	}
}

func TestRestartClearsPriorStopInHistory(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.installSelf("new binary")

	stoppedAt := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	h.now = stoppedAt
	if _, err := h.installer.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	h.now = stoppedAt.Add(1 * time.Minute)
	if _, err := h.installer.Restart(context.Background()); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	// Days later, service crashes without systemd timestamp; history must NOT
	// blame the old stop entry from before Restart.
	h.now = stoppedAt.Add(48 * time.Hour)
	if got, _ := h.installer.historyStoppedAt(); !got.IsZero() {
		t.Fatalf("historyStoppedAt after Restart = %v, want zero", got)
	}
}

func TestHistoryStoppedAtPreservesFailedRollbackThatNeverResumed(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	if err := AppendHistory(h.layout.HistoryPath(), HistoryEntry{
		Action:     ActionUpgrade,
		Result:     "failed",
		RolledBack: true,
		ReleaseID:  "v2.0.0",
		At:         "2026-12-28T10:01:00Z",
		StoppedAt:  "2026-12-28T10:00:00Z",
		// DowntimeSeconds == nil because restarting the previous binary failed.
	}, 0o600); err != nil {
		t.Fatal(err)
	}
	got, fromFailure := h.installer.historyStoppedAt()
	if !fromFailure || got.Format(time.RFC3339) != "2026-12-28T10:00:00Z" {
		t.Fatalf("historyStoppedAt = (%v, %v), want (2026-12-28T10:00:00Z, true)", got, fromFailure)
	}
}

func TestUpgradeRecordsTrueDowntimeWhenStoppedExternallyUnderSystemd(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.offline()
	// Operator ran `sudo systemctl stop gpuworks` directly 2 minutes ago.
	stoppedAt := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	h.now = stoppedAt.Add(2 * time.Minute)
	h.run.fail["sudo systemctl is-active --quiet gpuworks"] = errors.New("inactive")
	// Note: no `sudo` prefix — systemctl show runs directly so sudo env_reset
	// never strips LC_ALL=C / TZ=UTC.
	h.run.output["systemctl show -p InactiveEnterTimestamp --value gpuworks"] = "Mon 2026-12-28 10:00:00 UTC\n"
	h.run.on = func(cmd Command) {
		if cmd.String() == "sudo systemctl restart gpuworks" {
			h.now = h.now.Add(10 * time.Second)
		}
	}
	archive := h.writeArchive("v2.0.0", []byte("new binary"))

	report, err := h.installer.Upgrade(context.Background(), archiveReq(archive))
	if err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	if !report.StoppedPrior {
		t.Fatal("StoppedPrior = false, want true")
	}
	if !report.StoppedAt.Equal(stoppedAt) {
		t.Fatalf("StoppedAt = %v, want %v", report.StoppedAt, stoppedAt)
	}
	if want := 2*time.Minute + 10*time.Second; report.Downtime != want {
		t.Fatalf("Downtime = %v, want %v", report.Downtime, want)
	}
}

func TestInstallPreservesOriginalStopTimeAcrossRetryAfterFailure(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.installSelf("new binary")

	firstStop := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	h.now = firstStop

	// First attempt stops the active service and fails in Apply, leaving it stopped.
	failStep := &recordingStep{
		pending:  true,
		applyErr: errors.New("disk hiccup"),
		onApply:  func() { h.now = h.now.Add(20 * time.Second) },
	}
	h.installer.WithServiceStoppedSteps(failStep)
	req := h.quiet()
	req.Addr, req.AddrSet = "", false
	if _, err := h.installer.Install(context.Background(), req); err == nil || !strings.Contains(err.Error(), "disk hiccup") {
		t.Fatalf("first Install = %v, want disk hiccup", err)
	}

	// 5 minutes later, service is still stopped; operator retries and succeeds.
	h.run.fail["sudo systemctl is-active --quiet gpuworks"] = errors.New("inactive")
	h.now = firstStop.Add(5 * time.Minute)
	okStep := &recordingStep{
		pending: true,
		onApply: func() { h.now = h.now.Add(10 * time.Second) },
	}
	h.installer.WithServiceStoppedSteps(okStep)
	report, err := h.installer.Install(context.Background(), req)
	if err != nil {
		t.Fatalf("retry Install: %v", err)
	}
	if !report.StoppedPrior {
		t.Fatal("StoppedPrior = false, want true on retry")
	}
	if !report.StoppedAt.Equal(firstStop) {
		t.Fatalf("StoppedAt = %v, want original %v", report.StoppedAt, firstStop)
	}
	if want := 5*time.Minute + 10*time.Second; report.Downtime != want {
		t.Fatalf("Downtime = %v, want %v", report.Downtime, want)
	}
}

func TestConfirmStartRecordsConsoleUpgradeDowntime(t *testing.T) {
	h, _ := stageForGuard(t)
	guard, err := GuardStart(h.layout, "v2.0.0", ModeSystemd, h.now)
	if err != nil || guard.Pending == nil {
		t.Fatalf("GuardStart = %+v, %v", guard, err)
	}
	startedAt, err := time.Parse(time.RFC3339, guard.Pending.StartedAt)
	if err != nil {
		t.Fatalf("parse StartedAt %q: %v", guard.Pending.StartedAt, err)
	}
	confirmedAt := startedAt.Add(45 * time.Second)
	if err := ConfirmStart(h.layout, *guard.Pending, ModeSystemd, confirmedAt, DefaultBackupKeep); err != nil {
		t.Fatalf("ConfirmStart: %v", err)
	}
	entries, err := ReadHistory(h.layout.HistoryPath())
	if err != nil || len(entries) != 1 {
		t.Fatalf("ReadHistory = %+v, %v", entries, err)
	}
	if entries[0].StoppedAt != guard.Pending.StartedAt {
		t.Fatalf("StoppedAt = %q, want %q", entries[0].StoppedAt, guard.Pending.StartedAt)
	}
	if entries[0].DowntimeSeconds == nil || *entries[0].DowntimeSeconds != 45 {
		t.Fatalf("DowntimeSeconds = %v, want 45", entries[0].DowntimeSeconds)
	}
}

func TestParseSystemdTimestamp(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"Mon 2026-12-28 10:00:00 UTC", "2026-12-28T10:00:00Z", true},
		{"2026-12-28 10:00:00 UTC", "2026-12-28T10:00:00Z", true},
		{"2026-12-28T10:00:00Z", "2026-12-28T10:00:00Z", true},
		{"Mon 2026-12-28 18:00:00 +0800", "2026-12-28T10:00:00Z", true},
		{"Mon 2026-12-28 02:00:00 -08:00", "2026-12-28T10:00:00Z", true},
		// Ambiguous local zone abbreviations must be rejected rather than fabricated as UTC+0.
		{"Mon 2026-12-28 18:00:00 CST", "", false},
		{"Mon 2026-12-28 02:00:00 PST", "", false},
		{"", "", false},
		{"n/a", "", false},
		{"Thu 1970-01-01 00:00:00 UTC", "", false},
	}
	for _, tc := range cases {
		got, ok := parseSystemdTimestamp(tc.raw)
		if ok != tc.ok {
			t.Errorf("parseSystemdTimestamp(%q) ok = %v, want %v (got %v)", tc.raw, ok, tc.ok, got)
			continue
		}
		if ok && got.Format(time.RFC3339) != tc.want {
			t.Errorf("parseSystemdTimestamp(%q) = %s, want %s", tc.raw, got.Format(time.RFC3339), tc.want)
		}
	}
}

type recordingStep struct {
	pending  bool
	checkErr error
	applyErr error
	onApply  func()
}

func (s *recordingStep) Check(context.Context, Runner, Layout) (bool, error) {
	return s.pending, s.checkErr
}

func (s *recordingStep) Apply(context.Context, Runner, Layout, ServiceAccount) error {
	if s.onApply != nil {
		s.onApply()
	}
	return s.applyErr
}
