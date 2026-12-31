package selfinstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstallWithStoppedStepsAndColdBackupDoesSingleStop(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.installSelf("new binary")
	writeFile(t, filepath.Join(h.layout.DataDir, "stats.db"), "stats data", 0o600)
	writeFile(t, filepath.Join(h.layout.DataDir, "ux.db"), "ux data", 0o600)
	writeFile(t, filepath.Join(h.layout.DataDir, "images", "layer.bin"), "huge image", 0o644)
	writeFile(t, filepath.Join(h.layout.DataDir, "catalog-packages", "pkg.tar"), "huge pkg", 0o644)

	start := time.Date(2026, 12, 28, 11, 0, 0, 0, time.UTC)
	h.now = start
	step := &recordingStep{
		pending: true,
		onApply: func() { h.now = h.now.Add(8 * time.Second) },
	}
	h.installer.WithServiceStoppedSteps(step)

	coldPath := filepath.Join(t.TempDir(), "pre-switch.tgz")
	req := h.quiet()
	req.Addr, req.AddrSet = "", false
	req.ColdBackup = coldPath

	report, err := h.installer.Install(context.Background(), req)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if report.ColdBackup != coldPath {
		t.Fatalf("report.ColdBackup = %q, want %q", report.ColdBackup, coldPath)
	}
	if report.Downtime != 8*time.Second {
		t.Fatalf("report.Downtime = %v, want 8s", report.Downtime)
	}

	// Service must have been stopped exactly once.
	stops := 0
	for _, cmd := range h.run.executed() {
		if cmd == "sudo systemctl stop gpuworks" {
			stops++
		}
	}
	if stops != 1 {
		t.Fatalf("systemctl stop count = %d, want 1; commands: %v", stops, h.run.executed())
	}

	info, err := os.Stat(coldPath)
	if err != nil {
		t.Fatalf("stat cold backup: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("cold backup mode = %o, want 0600", info.Mode().Perm())
	}
	members := readArchive(t, coldPath)
	for _, want := range []string{"gpuworks", "server.yaml", "data/gpuworks.db", "data/master.key", "data/stats.db", "data/ux.db"} {
		if _, ok := members[want]; !ok {
			t.Errorf("cold backup missing %q; members = %v", want, members)
		}
	}
	for name := range members {
		if strings.HasPrefix(name, "data/images") || strings.HasPrefix(name, "data/catalog-packages") {
			t.Errorf("cold backup should exclude %q", name)
		}
	}

	entries, err := ReadHistory(h.layout.HistoryPath())
	if err != nil || len(entries) == 0 {
		t.Fatalf("ReadHistory = %+v, %v", entries, err)
	}
	last := entries[len(entries)-1]
	if last.ColdBackup != coldPath {
		t.Fatalf("history ColdBackup = %q, want %q", last.ColdBackup, coldPath)
	}
}

func TestInstallColdBackupWithoutStoppedStepsAndPostStopFailure(t *testing.T) {
	t.Run("happy path without stopped steps", func(t *testing.T) {
		h := newHarness(t, t.TempDir())
		h.writeExistingInstall("v1.0.0")
		h.installSelf("new binary")
		coldPath := filepath.Join(t.TempDir(), "plain-cold.tgz")

		req := h.quiet()
		req.Addr, req.AddrSet = "", false
		req.ColdBackup = coldPath
		report, err := h.installer.Install(context.Background(), req)
		if err != nil {
			t.Fatalf("Install: %v", err)
		}
		if report.ColdBackup != coldPath {
			t.Fatalf("report.ColdBackup = %q, want %q", report.ColdBackup, coldPath)
		}
		members := readArchive(t, coldPath)
		if _, ok := members["data/gpuworks.db"]; !ok {
			t.Fatalf("cold backup missing data/gpuworks.db: %v", members)
		}
	})

	t.Run("refuses cluster member without stopped steps", func(t *testing.T) {
		h := newHarness(t, t.TempDir())
		h.writeExistingInstall("v1.0.0")
		h.installSelf("new binary")
		writeFile(t, filepath.Join(h.layout.DataDir, "cluster-enrollment", "config.json"), `{"cluster_id":"c1"}`, 0o600)
		coldPath := filepath.Join(t.TempDir(), "cluster-cold.tgz")

		req := h.quiet()
		req.Addr, req.AddrSet = "", false
		req.ColdBackup = coldPath
		if _, err := h.installer.Install(context.Background(), req); err == nil || !strings.Contains(err.Error(), "cluster") {
			t.Fatalf("Install on cluster member = %v, want cluster refusal", err)
		}
		if h.run.ran("sudo systemctl stop gpuworks") {
			t.Fatalf("cluster member service was stopped: %v", h.run.executed())
		}
	})

	t.Run("failure after cold backup preserves path and records StoppedAt", func(t *testing.T) {
		h := newHarness(t, t.TempDir())
		h.writeExistingInstall("v1.0.0")
		h.installSelf("new binary")
		start := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		h.now = start
		h.run.fail["sudo systemctl daemon-reload"] = errors.New("systemd unreachable")
		coldPath := filepath.Join(t.TempDir(), "post-stop-fail.tgz")

		req := h.quiet()
		req.Addr, req.AddrSet = "", false
		req.ColdBackup = coldPath
		_, err := h.installer.Install(context.Background(), req)
		if err == nil || !strings.Contains(err.Error(), coldPath) {
			t.Fatalf("Install error = %v, want mention of preserved %s", err, coldPath)
		}
		entries, readErr := ReadHistory(h.layout.HistoryPath())
		if readErr != nil || len(entries) == 0 {
			t.Fatalf("ReadHistory = %+v, %v", entries, readErr)
		}
		last := entries[len(entries)-1]
		if last.Result != "failed" || last.StoppedAt != "2026-12-28T12:00:00Z" || last.ColdBackup != coldPath {
			t.Fatalf("failed history entry = %+v", last)
		}
	})
}

func TestColdBackupDataDirBasenameGpuworksDoesNotCollide(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "srv")
	dataDir := filepath.Join(base, "var", "lib", "gpuworks")
	h := newHarness(t, dir)
	h.layout.DataDir = dataDir
	h.installer = New(h.layout, h.deps, h.io)
	h.writeExistingInstall("v1.0.0")
	h.installSelf("new binary")

	coldPath := filepath.Join(t.TempDir(), "no-collision.tgz")
	req := h.quiet()
	req.Addr, req.AddrSet = "", false
	req.ColdBackup = coldPath
	if _, err := h.installer.Install(context.Background(), req); err != nil {
		t.Fatalf("Install: %v", err)
	}
	members := readArchive(t, coldPath)
	if _, ok := members["gpuworks"]; !ok {
		t.Fatalf("missing top-level binary gpuworks in archive")
	}
	if _, ok := members["data/gpuworks.db"]; !ok {
		t.Fatalf("missing fixed data/gpuworks.db prefix; got %v", members)
	}
	for name := range members {
		if strings.HasPrefix(name, "gpuworks/") {
			t.Fatalf("archive has colliding directory entry %q", name)
		}
	}
}

func TestStoppedStepsAbortRemovesOrphanColdBackup(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.installSelf("new binary")
	// Remove master.key after check so createBackup fails inside stopForStoppedSteps.
	coldPath := filepath.Join(t.TempDir(), "orphan.tgz")
	h.installer.WithServiceStoppedSteps(&recordingStep{pending: true})
	_ = os.Remove(filepath.Join(h.layout.DataDir, "master.key"))

	req := h.quiet()
	req.Addr, req.AddrSet = "", false
	req.ColdBackup = coldPath
	if _, err := h.installer.Install(context.Background(), req); err == nil {
		t.Fatal("expected error when master.key missing for pre-install snapshot")
	}
	if _, err := os.Stat(coldPath); !os.IsNotExist(err) {
		t.Fatalf("orphan cold backup %s was left behind after pre-mutation abort", coldPath)
	}
}

func TestColdBackupFailureRestartsOnlyIfPreviouslyActiveAndCleansPartFile(t *testing.T) {
	for _, wasActive := range []bool{true, false} {
		name := "wasActive=true"
		if !wasActive {
			name = "wasActive=false"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, t.TempDir())
			h.writeExistingInstall("v1.0.0")
			h.installSelf("new binary")
			if !wasActive {
				h.run.fail["sudo systemctl is-active --quiet gpuworks"] = errors.New("inactive")
			}
			outDir := t.TempDir()
			coldPath := filepath.Join(outDir, "fail.tgz")
			// Make createColdBackup fail via a canceled context right after stop.
			ctx, cancel := context.WithCancel(context.Background())
			h.run.on = func(cmd Command) {
				if cmd.String() == "sudo systemctl stop gpuworks" {
					cancel()
				}
			}
			req := h.quiet()
			req.Addr, req.AddrSet = "", false
			req.ColdBackup = coldPath
			if _, err := h.installer.Install(ctx, req); err == nil {
				t.Fatal("expected cold backup failure on canceled context")
			}
			restarted := h.run.ran("sudo systemctl restart gpuworks")
			if restarted != wasActive {
				t.Fatalf("restarted = %v, want %v", restarted, wasActive)
			}
			if entries, err := os.ReadDir(outDir); err != nil || len(entries) != 0 {
				t.Fatalf("leftover files in outDir: %v (err=%v)", entries, err)
			}
		})
	}
}

func TestUpgradeWithColdBackupIncludesReplicaHelperAndStats(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.offline()
	h.replicaOnly()
	writeFile(t, filepath.Join(h.layout.Dir, helperName), "old helper", 0o755)
	writeFile(t, filepath.Join(h.layout.DataDir, "stats.db"), "stats data", 0o600)
	writeFile(t, filepath.Join(h.layout.DataDir, "ux.db"), "ux data", 0o600)
	writeFile(t, filepath.Join(h.layout.DataDir, "images", "skip.bin"), "skip", 0o644)

	archive := h.writeArchive("v2.0.0", []byte("new binary"))
	coldPath := filepath.Join(t.TempDir(), "pre-upgrade.tgz")
	req := archiveReq(archive)
	req.ColdBackup = coldPath

	report, err := h.installer.Upgrade(context.Background(), req)
	if err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	if report.ColdBackup != coldPath {
		t.Fatalf("report.ColdBackup = %q, want %q", report.ColdBackup, coldPath)
	}
	members := readArchive(t, coldPath)
	for _, want := range []string{"gpuworks", "gpuworks-dqlite", "server.yaml", "data/master.key", "data/stats.db", "data/ux.db"} {
		if _, ok := members[want]; !ok {
			t.Errorf("cold backup missing %q", want)
		}
	}
	foundReplica := false
	for name := range members {
		if strings.HasPrefix(name, "data/gpuworks.db.dqlite/") {
			foundReplica = true
		}
		if strings.HasPrefix(name, "data/images") {
			t.Errorf("cold backup should exclude %q", name)
		}
	}
	if !foundReplica {
		t.Errorf("cold backup missing replicated database members: %v", members)
	}
}

func TestColdBackupArchivesRealFilesWhenDataDirIsSymlink(t *testing.T) {
	base := t.TempDir()
	realData := filepath.Join(base, "real-data")
	if err := os.MkdirAll(realData, 0o755); err != nil {
		t.Fatal(err)
	}
	srvDir := filepath.Join(base, "server")
	if err := os.MkdirAll(srvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dataLink := filepath.Join(srvDir, "data")
	if err := os.Symlink(realData, dataLink); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, srvDir)
	h.layout.DataDir = dataLink
	h.installer = New(h.layout, h.deps, h.io)
	h.writeExistingInstall("v1.0.0")
	h.installSelf("new binary")
	payload := strings.Repeat("real-db-bytes-", 200)
	writeFile(t, filepath.Join(realData, "gpuworks.db"), payload, 0o600)
	writeFile(t, filepath.Join(realData, "stats.db"), "stats-bytes", 0o600)
	writeFile(t, filepath.Join(realData, "images", "skip.bin"), "skip-me", 0o644)

	measured, err := h.installer.coldBackupBytes()
	if err != nil {
		t.Fatalf("coldBackupBytes: %v", err)
	}
	if measured < uint64(len(payload)) {
		t.Fatalf("coldBackupBytes() = %d, want at least %d (symlinked DataDir was not descended)", measured, len(payload))
	}

	coldPath := filepath.Join(t.TempDir(), "symlink-data.tgz")
	req := h.quiet()
	req.Addr, req.AddrSet = "", false
	req.ColdBackup = coldPath
	if _, err := h.installer.Install(context.Background(), req); err != nil {
		t.Fatalf("Install: %v", err)
	}
	members := readArchive(t, coldPath)
	if got := members["data/gpuworks.db"]; got != payload {
		t.Fatalf("archived data/gpuworks.db len = %d, want %d", len(got), len(payload))
	}
	if got := members["data/stats.db"]; got != "stats-bytes" {
		t.Fatalf("archived data/stats.db = %q, want stats-bytes", got)
	}
	if _, ok := members["data/master.key"]; !ok {
		t.Fatalf("archived symlinked data dir missing data/master.key: %v", members)
	}
	for name := range members {
		if strings.HasPrefix(name, "data/images") {
			t.Fatalf("symlinked data dir cold backup should exclude %q", name)
		}
	}
}

func TestColdBackupFailsOnDanglingDataDirSymlink(t *testing.T) {
	srvDir := t.TempDir()
	dataLink := filepath.Join(srvDir, "data")
	missingTarget := filepath.Join(t.TempDir(), "does-not-exist")
	if err := os.Symlink(missingTarget, dataLink); err != nil {
		t.Fatalf("symlink data dir: %v", err)
	}

	h := newHarness(t, srvDir)
	h.layout.DataDir = dataLink
	h.installer = New(h.layout, h.deps, h.io)

	if _, err := h.installer.coldBackupBytes(); err == nil || !strings.Contains(err.Error(), "broken symlink") {
		t.Fatalf("coldBackupBytes() err = %v, want broken symlink error", err)
	}
	coldPath := filepath.Join(t.TempDir(), "dangling.tgz")
	if err := h.installer.createColdBackup(context.Background(), coldPath); err == nil || !strings.Contains(err.Error(), "broken symlink") {
		t.Fatalf("createColdBackup() err = %v, want broken symlink error", err)
	}
	if _, err := os.Stat(coldPath); !os.IsNotExist(err) {
		t.Fatalf("cold backup %s should not be created on dangling data symlink", coldPath)
	}
}

func TestUpgradePreMutationAbortRemovesOrphanColdBackup(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.offline()
	// Make createBackup fail after createColdBackup by making backups/ a file.
	_ = os.RemoveAll(h.layout.BackupsDir)
	writeFile(t, h.layout.BackupsDir, "not a dir", 0o600)

	archive := h.writeArchive("v2.0.0", []byte("new binary"))
	coldPath := filepath.Join(t.TempDir(), "upgrade-orphan.tgz")
	req := archiveReq(archive)
	req.ColdBackup = coldPath
	if _, err := h.installer.Upgrade(context.Background(), req); err == nil {
		t.Fatal("expected Upgrade error when backups/ is not a directory")
	}
	if _, err := os.Stat(coldPath); !os.IsNotExist(err) {
		t.Fatalf("orphan cold backup %s left behind after Upgrade pre-mutation abort", coldPath)
	}
}

func TestUpgradeWithColdBackupRollbackPreservesColdBackup(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.offline()
	h.healthVersion = "v1.0.0"
	h.installer.deps.HealthTimeout = 50 * time.Millisecond
	archive := h.writeArchive("v2.0.0", []byte("broken binary"))
	coldPath := filepath.Join(t.TempDir(), "rollback-cold.tgz")
	req := archiveReq(archive)
	req.ColdBackup = coldPath

	if _, err := h.installer.Upgrade(context.Background(), req); err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("Upgrade = %v, want rollback error", err)
	}
	if _, err := os.Stat(coldPath); err != nil {
		t.Fatalf("cold backup missing after rollback: %v", err)
	}
}

func TestColdBackupPreflightRefusesBeforeStoppingService(t *testing.T) {
	t.Run("target already exists", func(t *testing.T) {
		h := newHarness(t, t.TempDir())
		h.writeExistingInstall("v1.0.0")
		h.installSelf("new binary")
		existing := filepath.Join(t.TempDir(), "exists.tgz")
		writeFile(t, existing, "keep me", 0o600)
		req := h.quiet()
		req.Addr, req.AddrSet = "", false
		req.ColdBackup = existing
		if _, err := h.installer.Install(context.Background(), req); err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("Install = %v, want already exists error", err)
		}
		if h.run.ran("sudo systemctl stop gpuworks") {
			t.Fatalf("service was stopped despite preflight refusal: %v", h.run.executed())
		}
		if got := readFile(t, existing); got != "keep me" {
			t.Fatalf("existing file overwritten: %q", got)
		}
	})

	t.Run("target inside data directory", func(t *testing.T) {
		h := newHarness(t, t.TempDir())
		h.writeExistingInstall("v1.0.0")
		h.installSelf("new binary")
		req := h.quiet()
		req.Addr, req.AddrSet = "", false
		req.ColdBackup = filepath.Join(h.layout.DataDir, "bad.tgz")
		if _, err := h.installer.Install(context.Background(), req); err == nil || !strings.Contains(err.Error(), "outside the data directory") {
			t.Fatalf("Install = %v, want outside data directory error", err)
		}
		if h.run.ran("sudo systemctl stop gpuworks") {
			t.Fatalf("service was stopped: %v", h.run.executed())
		}
	})

	t.Run("target inside symlinked data directory", func(t *testing.T) {
		base := t.TempDir()
		realData := filepath.Join(base, "real-data")
		if err := os.MkdirAll(realData, 0o755); err != nil {
			t.Fatal(err)
		}
		srvDir := filepath.Join(base, "server")
		if err := os.MkdirAll(srvDir, 0o755); err != nil {
			t.Fatal(err)
		}
		dataLink := filepath.Join(srvDir, "data")
		if err := os.Symlink(realData, dataLink); err != nil {
			t.Fatal(err)
		}
		h := newHarness(t, srvDir)
		h.layout.DataDir = dataLink
		h.installer = New(h.layout, h.deps, h.io)
		h.writeExistingInstall("v1.0.0")
		h.installSelf("new binary")
		req := h.quiet()
		req.Addr, req.AddrSet = "", false
		req.ColdBackup = filepath.Join(realData, "self-archive.tgz")
		if _, err := h.installer.Install(context.Background(), req); err == nil || !strings.Contains(err.Error(), "resolves inside the data directory") {
			t.Fatalf("Install = %v, want symlink containment refusal", err)
		}
		if h.run.ran("sudo systemctl stop gpuworks") {
			t.Fatalf("service was stopped despite symlink bypass refusal: %v", h.run.executed())
		}
	})

	t.Run("unwritable parent directory", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses 0500 directory write permission check")
		}
		h := newHarness(t, t.TempDir())
		h.writeExistingInstall("v1.0.0")
		h.installSelf("new binary")
		roDir := filepath.Join(t.TempDir(), "readonly")
		if err := os.Mkdir(roDir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })
		req := h.quiet()
		req.Addr, req.AddrSet = "", false
		req.ColdBackup = filepath.Join(roDir, "cant-write.tgz")
		if _, err := h.installer.Install(context.Background(), req); err == nil || !strings.Contains(err.Error(), "not writable") {
			t.Fatalf("Install = %v, want not writable error", err)
		}
		if h.run.ran("sudo systemctl stop gpuworks") {
			t.Fatalf("service was stopped despite unwritable parent: %v", h.run.executed())
		}
	})

	t.Run("no existing installation", func(t *testing.T) {
		h := newHarness(t, t.TempDir())
		h.installSelf("new binary")
		req := h.quiet()
		req.ColdBackup = filepath.Join(t.TempDir(), "fresh.tgz")
		if _, err := h.installer.Install(context.Background(), req); err == nil || !strings.Contains(err.Error(), "requires an existing installation") {
			t.Fatalf("Install = %v, want requires existing installation error", err)
		}
	})

	t.Run("insufficient free space", func(t *testing.T) {
		h := newHarness(t, t.TempDir())
		h.writeExistingInstall("v1.0.0")
		h.offline()
		h.freeBytes = 1
		archive := h.writeArchive("v2.0.0", []byte("new binary"))
		req := archiveReq(archive)
		req.ColdBackup = filepath.Join(t.TempDir(), "small.tgz")
		if _, err := h.installer.Upgrade(context.Background(), req); err == nil || !strings.Contains(err.Error(), "bytes") {
			t.Fatalf("Upgrade = %v, want free space error", err)
		}
		if h.run.ran("sudo systemctl stop gpuworks") {
			t.Fatalf("service was stopped despite low space: %v", h.run.executed())
		}
	})
}

func TestUpgradeCheckValidatesColdBackupWithoutWriting(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.offline()
	archive := h.writeArchive("v2.0.0", []byte("new binary"))
	coldPath := filepath.Join(t.TempDir(), "check.tgz")
	req := archiveReq(archive)
	req.Check = true
	req.ColdBackup = coldPath

	report, err := h.installer.Upgrade(context.Background(), req)
	if err != nil || !report.Checked {
		t.Fatalf("Upgrade --check = %+v, %v", report, err)
	}
	if _, err := os.Stat(coldPath); !os.IsNotExist(err) {
		t.Fatalf("--check wrote cold backup: %v", err)
	}
}
