package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/app"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

type cliAuditModule struct{}

func (cliAuditModule) Name() string    { return "cliaudit" }
func (cliAuditModule) UsesAuditStore() {}

func cliProductCode(err error) string {
	var p *messages.ProductError
	if errors.As(err, &p) {
		return p.Code()
	}
	var e *extapi.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// buildClusterBackupArchive writes a valid cluster backup tar archive matching
// app.InspectClusterBackup's format with database.sqlite taken from dbFile.
func buildClusterBackupArchive(t *testing.T, dbFile string, corruptDigest bool) string {
	t.Helper()
	dbBytes, err := os.ReadFile(dbFile)
	if err != nil {
		t.Fatal(err)
	}
	entries := []struct {
		name string
		data []byte
	}{
		{"database/gpuworks.db", dbBytes},
		{"master.key", []byte("test-master-key")},
		{"cluster-enrollment/config.json", []byte(`{"cluster_id":"0123456789abcdef"}`)},
		{"cluster-enrollment/ca.pem", []byte("ca-pem")},
		{"cluster-enrollment/ca.key", []byte("ca-key")},
		{"cluster-enrollment/master.binding", []byte("binding")},
		{"cluster-enrollment/server.pem", []byte("server-pem")},
		{"cluster-enrollment/server.key", []byte("server-key")},
	}
	manifest := app.ClusterBackupManifest{
		Format:           app.ClusterBackupFormat,
		CreatedAt:        time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC),
		ClusterID:        "0123456789abcdef0123456789abcdef",
		CAFingerprint:    strings.Repeat("a", 64),
		Protocol:         store.ClusterProtocolVersion,
		MemberAddress:    "127.0.0.1:19001",
		MemberKey:        strings.Repeat("b", 64),
		EnrollmentListen: "127.0.0.1:19443",
		Migrations:       []int{1},
		IndexFrom:        1,
		IndexTo:          1,
	}
	for _, e := range entries {
		sum := sha256.Sum256(e.data)
		digest := hex.EncodeToString(sum[:])
		if corruptDigest && e.name == "database/gpuworks.db" {
			digest = strings.Repeat("0", 64)
		}
		manifest.Files = append(manifest.Files, app.ClusterBackupFile{
			Name: e.name, Size: int64(len(e.data)), SHA256: digest,
		})
	}
	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	writeEntry := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{
			Name: name, Mode: 0o600, Size: int64(len(data)),
			ModTime: manifest.CreatedAt, Typeflag: tar.TypeReg, Format: tar.FormatPAX,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	writeEntry("manifest.json", manifestRaw)
	for _, e := range entries {
		writeEntry(e.name, e.data)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "cluster-backup.tar")
	if err := os.WriteFile(dest, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return dest
}

func TestEnvReadMaintenanceStoreAndClusterBackupStore(t *testing.T) {
	origBackend := servingBackend
	servingBackend = func() store.RuntimeBackend { return store.RuntimeBackend{} }
	defer func() { servingBackend = origBackend }()

	auditEnv := Env{Extensions: app.Extensions{Modules: []app.Module{cliAuditModule{}}}}
	plainEnv := Env{}

	// Prepare an audited SQLite DB with a valid chain.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "gpuworks.db")
	st, err := store.OpenWith(dbPath, bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.SetAuditRetentionDays(t.Context(), store.SystemAudit(store.AuditSourceSeed, "audit.retention_set"), 90); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error; err != nil {
		t.Fatal(err)
	}

	// 1) ReadMaintenanceStore works while server/store is running (WAL).
	ro, err := auditEnv.ReadMaintenanceStore(dir, "")
	if err != nil {
		t.Fatalf("ReadMaintenanceStore running: %v", err)
	}
	chk, err := ro.VerifyAuditChain(context.Background(), nil, 0)
	if err != nil || !chk.Done || chk.Checked != 1 || len(chk.Breaks) != 0 {
		t.Fatalf("verify running = %+v, %v", chk, err)
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// 2) ReadClusterBackupStore verifies archive, checks audit chain, leaves archive untouched.
	archive := buildClusterBackupArchive(t, dbPath, false)
	archiveBefore, _ := os.ReadFile(archive)
	imgStore, err := auditEnv.ReadClusterBackupStore(archive)
	if err != nil {
		t.Fatalf("ReadClusterBackupStore: %v", err)
	}
	chk2, err := imgStore.VerifyAuditChain(context.Background(), nil, 0)
	if err != nil || !chk2.Done || chk2.Checked != 1 || len(chk2.Breaks) != 0 || !bytes.Equal(chk2.Last.Hash, chk.Last.Hash) {
		t.Fatalf("verify backup image = %+v, %v", chk2, err)
	}
	if err := imgStore.Close(); err != nil {
		t.Fatal(err)
	}
	archiveAfter, _ := os.ReadFile(archive)
	if !bytes.Equal(archiveBefore, archiveAfter) {
		t.Fatal("ReadClusterBackupStore mutated the backup archive")
	}

	// 3) Archive with manifest mismatch is refused BEFORE opening image.
	badArchive := buildClusterBackupArchive(t, dbPath, true)
	if _, err := auditEnv.ReadClusterBackupStore(badArchive); !errors.Is(err, app.ErrClusterBackupInvalid) {
		t.Errorf("corrupt archive = %v, want ErrClusterBackupInvalid", err)
	}

	// 4) Non-audit build refuses audited backup image with AUDIT_REQUIRED.
	if _, err := plainEnv.ReadClusterBackupStore(archive); cliProductCode(err) != messages.ErrorAuditRequired {
		t.Errorf("plain build backup image = %v, want AUDIT_REQUIRED", err)
	}

	// 5) Tampered DB image (with matching manifest) reports AUDIT_CHAIN_BROKEN at row 1.
	st2, err := store.OpenWith(dbPath, bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st2.DB().Exec("UPDATE audit_events SET actor_name = 'evil' WHERE id = 1").Error; err != nil {
		t.Fatal(err)
	}
	if err := st2.DB().Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error; err != nil {
		t.Fatal(err)
	}
	_ = st2.Close()
	tamperedArchive := buildClusterBackupArchive(t, dbPath, false)
	imgTampered, err := auditEnv.ReadClusterBackupStore(tamperedArchive)
	if err != nil {
		t.Fatal(err)
	}
	chkT, err := imgTampered.VerifyAuditChain(context.Background(), nil, 0)
	_ = imgTampered.Close()
	if err != nil || len(chkT.Breaks) != 1 || chkT.Breaks[0] != 1 {
		t.Fatalf("tampered image verify = %+v, %v; want break at id 1", chkT, err)
	}

	// 6) Too-new audit marker refuses with PLUGIN_STATE_TOO_NEW; pre-audit image refuses with AUDIT_NOT_ENABLED.
	st3, err := store.OpenWith(dbPath, bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = st3.DB().Exec("UPDATE plugin_markers SET version = ? WHERE name = ?", store.AuditMarkerVersion+1, store.AuditMarker).Error
	_ = st3.DB().Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error
	_ = st3.Close()
	if _, err := auditEnv.ReadClusterBackupStore(buildClusterBackupArchive(t, dbPath, false)); cliProductCode(err) != extapi.ErrorStateTooNew {
		t.Errorf("too-new backup image = %v, want PLUGIN_STATE_TOO_NEW", err)
	}

	plainDB := filepath.Join(t.TempDir(), "plain.db")
	ps, err := store.OpenWith(plainDB, bus.New(), store.OpenOptions{Audit: false})
	if err != nil {
		t.Fatal(err)
	}
	_ = ps.DB().Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error
	_ = ps.Close()
	if _, err := auditEnv.ReadClusterBackupStore(buildClusterBackupArchive(t, plainDB, false)); cliProductCode(err) != messages.ErrorAuditNotEnabled {
		t.Errorf("pre-audit backup image = %v, want AUDIT_NOT_ENABLED", err)
	}
}
