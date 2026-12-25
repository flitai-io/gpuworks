//go:build linux && dqlite

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/testport"
)

type testAuditModule struct{}

func (testAuditModule) Name() string         { return "test_audit" }
func (testAuditModule) UsesAuditStore()      {}
func (testAuditModule) Register(*Host) error { return nil }

func TestAuditClusterBackupVerifyAndRestoreOnDqlite(t *testing.T) {
	t.Setenv("GPUWORKS_MASTER_SECRET", "")
	cfg := Config{
		DataDir:       t.TempDir(),
		Addr:          "127.0.0.1:0",
		AdminUser:     "admin",
		AdminPassword: "gpuworks-test-password-2026",
		Extensions:    Extensions{Modules: []Module{testAuditModule{}}},
	}
	a, err := New(cfg, enrollmentNativeLog())
	if err != nil {
		t.Fatalf("New audited dqlite app: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("Close initial app: %v", err)
	}
	enrollmentAddress := testport.Address(t)
	if err := os.Chmod(cfg.DataDir, 0750); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	if _, err := InitializeEnrollment(ctx, cfg, enrollmentAddress, "https://"+enrollmentAddress); err != nil {
		t.Fatal(err)
	}
	address := testport.Address(t)
	if _, err := ActivateDatabaseAddress(ctx, cfg, address); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.DataDir, "gpuworks.db")
	running, err := store.OpenRuntimeWith(ctx, path, bus.New(), store.OpenOptions{Backend: store.ReplicatedBackend(), Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = running.Close()
		}
	}()

	actor := store.Audit{
		ActorKind: auditlog.ActorSession,
		ActorName: "admin",
		Action:    "priority_class.create",
		RequestID: "req-1",
	}
	if err := running.CreatePriorityClass(actor, &store.PriorityClass{Name: "gold", Value: 20}); err != nil {
		t.Fatalf("CreatePriorityClass: %v", err)
	}
	retActor := actor
	retActor.Action = "audit.retention_set"
	if _, _, changed, err := running.SetAuditRetentionDays(ctx, retActor, 120); err != nil || !changed {
		t.Fatalf("SetAuditRetentionDays: changed=%v err=%v", changed, err)
	}
	// Populate enough rows to trigger one size-trim batch so the backup image
	// starts behind an audit.trim_size anchor.
	running.SetAuditSizeLimits(220, 200)
	for i := range 220 {
		a := store.Audit{
			ActorKind: auditlog.ActorSession,
			ActorName: "admin",
			Action:    "priority_class.create",
			RequestID: fmt.Sprintf("req-fill-%d", i),
		}
		if err := running.AppendAudit(ctx, a, store.AuditEventObject(uint64(i+1)), auditlog.ResultOK, ""); err != nil {
			t.Fatalf("AppendAudit(%d): %v", i, err)
		}
	}
	trimRes, err := running.TrimAuditEvents(ctx, time.Now().UTC(), true, time.Minute, nil)
	if err != nil || trimRes.SizeDeleted != 200 {
		t.Fatalf("TrimAuditEvents = %+v, %v", trimRes, err)
	}
	preBackupCheck, err := running.VerifyAuditChain(ctx, nil, 0)
	if err != nil || !preBackupCheck.Done || len(preBackupCheck.Breaks) != 0 || preBackupCheck.StartAnchorAction != auditlog.ActionTrimSize {
		t.Fatalf("pre-backup VerifyAuditChain = %+v, %v", preBackupCheck, err)
	}

	// BackupCluster succeeds on an audited cluster even with default Config
	// (no Extensions needed for read-only material/image inspection).
	backups := t.TempDir()
	backup, err := BackupCluster(ctx, Config{DataDir: cfg.DataDir}, ClusterBackupOptions{Dir: backups, Timeout: 60 * time.Second})
	if err != nil {
		t.Fatalf("BackupCluster: %v", err)
	}

	// Offline backup verification via ExtractClusterBackupDatabase + OpenAuditDatabaseImage.
	extractDir := t.TempDir()
	extractedDB, err := ExtractClusterBackupDatabase(backup.Path, extractDir)
	if err != nil {
		t.Fatalf("ExtractClusterBackupDatabase: %v", err)
	}
	backupStore, err := store.OpenAuditDatabaseImage(ctx, extractedDB, true, nil)
	if err != nil {
		t.Fatalf("OpenAuditDatabaseImage: %v", err)
	}
	backupCheck, err := backupStore.VerifyAuditChain(ctx, nil, 0)
	_ = backupStore.Close()
	if err != nil || !backupCheck.Done || len(backupCheck.Breaks) != 0 ||
		backupCheck.StartAnchorAction != auditlog.ActionTrimSize ||
		backupCheck.Last == nil || preBackupCheck.Last == nil ||
		backupCheck.Last.ID != preBackupCheck.Last.ID {
		t.Fatalf("backup VerifyAuditChain = %+v, %v (preBackup Last=%+v)", backupCheck, err, preBackupCheck.Last)
	}

	if err := running.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true

	// Restoring an audited archive without an AuditStoreUser module refuses with AUDIT_REQUIRED.
	refusedDir := filepath.Join(t.TempDir(), "no-audit")
	_, err = RestoreClusterMember(ctx, Config{DataDir: refusedDir}, backup.Path, ClusterRestoreOptions{Timeout: 120 * time.Second})
	var pe *messages.ProductError
	if !errors.As(err, &pe) || pe.Code() != messages.ErrorAuditRequired {
		t.Fatalf("restore without audit module = %v, want AUDIT_REQUIRED", err)
	}

	// Restoring with an AuditStoreUser module succeeds and appends audit.restore in TakeRestoredImage.
	restoredDir := filepath.Join(t.TempDir(), "restored")
	restoreCfg := Config{DataDir: restoredDir, Extensions: Extensions{Modules: []Module{testAuditModule{}}}}
	if _, err := RestoreClusterMember(ctx, restoreCfg, backup.Path, ClusterRestoreOptions{Timeout: 120 * time.Second}); err != nil {
		t.Fatalf("RestoreClusterMember with audit: %v", err)
	}

	reopened, err := store.OpenRuntimeWith(ctx, filepath.Join(restoredDir, "gpuworks.db"), bus.New(), store.OpenOptions{Backend: store.ReplicatedBackend(), Audit: true})
	if err != nil {
		t.Fatalf("reopen restored audited member: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	postCheck, err := reopened.VerifyAuditChain(ctx, nil, 0)
	if err != nil || !postCheck.Done || len(postCheck.Breaks) != 0 {
		t.Fatalf("post-restore VerifyAuditChain = %+v, %v", postCheck, err)
	}
	if postCheck.Last == nil || postCheck.Last.ID != preBackupCheck.Last.ID+1 {
		t.Fatalf("post-restore Last = %+v, want ID %d (one audit.restore appended)", postCheck.Last, preBackupCheck.Last.ID+1)
	}
	tail, err := reopened.ReadAuditChainAfter(ctx, preBackupCheck.Last.ID, 10)
	if err != nil || len(tail) != 1 {
		t.Fatalf("tail after pre-backup head = %+v, %v", tail, err)
	}
	if tail[0].Action != auditlog.ActionRestore || tail[0].ActorKind != auditlog.ActorSystem ||
		tail[0].ActorName != "restore" || tail[0].ObjectKind == nil || *tail[0].ObjectKind != "audit_event" ||
		tail[0].ObjectID == nil || *tail[0].ObjectID != strconv.FormatUint(preBackupCheck.Last.ID, 10) {
		t.Fatalf("audit.restore row = %+v", tail[0])
	}
}
