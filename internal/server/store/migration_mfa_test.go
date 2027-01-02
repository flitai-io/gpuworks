package store

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/extpkg/compat"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

// mfaFactorsDB is a file database migrated through every migration before
// mfa, holding an administrator.
func mfaFactorsDB(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gpuworks.db")
	db := openTestSQLiteFile(t, path, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	m := migrationByName(t, "mfa")
	var before []migration
	for _, each := range migrations {
		if each.Version < m.Version {
			before = append(before, each)
		}
	}
	if err := migrateDB(db, before); err != nil {
		t.Fatalf("migrating to the version before %d: %v", m.Version, err)
	}
	if err := db.Exec(`INSERT INTO users (id, tenant_id, username, role, local_admin, created_at, updated_at) VALUES (7, 1, 'admin', 'admin', 1, '2026-01-02 03:04:05', '2026-01-03 03:04:05')`).Error; err != nil {
		t.Fatal(err)
	}
	return db, path
}

func mfaSchema(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var rows []string
	if err := db.Raw(`SELECT name || ': ' || sql FROM sqlite_schema WHERE tbl_name IN ('mfa_factors', 'mfa_totp_factors', 'mfa_recovery_codes', 'mfa_challenges') AND sql IS NOT NULL ORDER BY name`).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return strings.Join(rows, "\n")
}

// Migration 319 creates the three tables empty with their tenant CHECKs and
// index, changes no account, and running it again changes nothing.
//
//	go test -tags tenantguard ./internal/server/store -run 'MFAFactorsMigration|TestUpgradedAndNewDatabasesHaveTheSameMFATables'
func TestMFAFactorsMigrationCreatesTheTables(t *testing.T) {
	db, _ := mfaFactorsDB(t)
	m := migrationByName(t, "mfa")
	if m.Version != 319 || LatestMigration(false) < m.Version {
		t.Fatalf("mfa is migration %d, want 319 at or before the head (%d)", m.Version, LatestMigration(false))
	}
	rows := accountRows(t, db)
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if got := accountRows(t, db); fmt.Sprint(got) != fmt.Sprint(rows) {
		t.Fatalf("accounts changed by the migration:\nbefore %v\nafter  %v", rows, got)
	}
	schema := mfaSchema(t, db)
	for _, want := range []string{
		"mfa_factors: CREATE TABLE `mfa_factors`",
		"CONSTRAINT `chk_mfa_factors_tenant_id` CHECK (tenant_id > 0)",
		"idx_mfa_factors_tenant_user: CREATE INDEX `idx_mfa_factors_tenant_user` ON `mfa_factors`(`tenant_id`,`user_id`)",
		"mfa_totp_factors: CREATE TABLE `mfa_totp_factors`",
		"CONSTRAINT `chk_mfa_totp_factors_tenant_id` CHECK (tenant_id > 0)",
		"CONSTRAINT `chk_mfa_totp_factors_last_step` CHECK (last_step >= 0)",
		"PRIMARY KEY (`factor_id`)",
		"mfa_challenges: CREATE TABLE `mfa_challenges`",
		"CONSTRAINT `chk_mfa_challenges_tenant_id` CHECK (tenant_id > 0)",
		"idx_mfa_challenges_tenant_token: CREATE UNIQUE INDEX `idx_mfa_challenges_tenant_token` ON `mfa_challenges`(`tenant_id`,`token_hash`)",
	} {
		if !strings.Contains(schema, want) {
			t.Errorf("schema has no %q:\n%s", want, schema)
		}
	}
	if err := db.Exec(`INSERT INTO mfa_factors (tenant_id, user_id, method, created_at) VALUES (0, 7, 'totp', '2026-01-01')`).Error; err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("a factor without a tenant = %v, want the CHECK refusal", err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(addMFA); err != nil {
		t.Fatalf("the step itself again: %v", err)
	}
	if got := mfaSchema(t, db); got != schema {
		t.Fatalf("schema after a second run\n%s\nwant\n%s", got, schema)
	}
	var records int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&records).Error; err != nil || records != 1 {
		t.Fatalf("migration records=%d err=%v, want 1", records, err)
	}
}

// A failure after the tables were created rolls back the tables and the
// migration record together, and the next start repeats the step.
func TestMFAFactorsMigrationRollsBackItsStepAndRecord(t *testing.T) {
	db, _ := mfaFactorsDB(t)
	m := migrationByName(t, "mfa")
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		if !tx.Migrator().HasTable("mfa_totp_factors") {
			return fmt.Errorf("the step did not run before the injected failure")
		}
		return fmt.Errorf("injected failure after the schema change")
	}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("the injected failure did not fail the migration")
	}
	if got := mfaSchema(t, db); got != "" {
		t.Fatalf("tables survived the rollback:\n%s", got)
	}
	var records int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&records).Error; err != nil || records != 0 {
		t.Fatalf("migration records=%d err=%v, want 0", records, err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("the retried migration failed: %v", err)
	}
	if mfaSchema(t, db) == "" {
		t.Fatal("the retried migration created nothing")
	}
}

// A database upgraded through 319 and a new one have the same tables, and the
// entities write and read them.
func TestUpgradedAndNewDatabasesHaveTheSameMFATables(t *testing.T) {
	_, path := mfaFactorsDB(t)
	upgraded, err := Open(path, bus.New())
	if err != nil {
		t.Fatalf("upgrading: %v", err)
	}
	t.Cleanup(func() { _ = upgraded.Close() })
	fresh, err := Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fresh.Close() })
	if got, want := mfaSchema(t, upgraded.DB()), mfaSchema(t, fresh.DB()); got != want || want == "" {
		t.Fatalf("upgraded\n%s\nnew\n%s", got, want)
	}
}

// Migration 319 writes the mfa marker at the version this build reads, so a
// database with it starts here; a build that does not know the marker, and
// would let an account with a factor sign in with its password alone,
// refuses it, and so does one that reads an older version (ADR 0143).
//
//	go test -tags tenantguard ./internal/server/store -run TestTheMFAMarker
func TestTheMFAMarkerIsWrittenAndReadByThisBuild(t *testing.T) {
	db, _ := mfaFactorsDB(t)
	if err := migrateDB(db, []migration{migrationByName(t, "mfa")}); err != nil {
		t.Fatal(err)
	}
	var rows []PluginMarker
	if err := db.Where("name = ?", MFAMarker).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Version != 1 {
		t.Fatalf("mfa marker after migration 319 = %+v, want version 1", rows)
	}
	if err := migrateDB(db, []migration{migrationByName(t, "mfa_recovery_codes_and_enrollment")}); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("name = ?", MFAMarker).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Version != MFAMarkerVersion {
		t.Fatalf("mfa marker after migration 358 = %+v, want version %d", rows, MFAMarkerVersion)
	}
	if got, ok := compat.CoreMarkers()[MFAMarker]; !ok || got != MFAMarkerVersion {
		t.Fatalf("compat reads %s at %d (listed %v), the store writes %d", MFAMarker, got, ok, MFAMarkerVersion)
	}
	stored := []extapi.Marker{{Name: MFAMarker, Version: MFAMarkerVersion, WrittenBy: "v26.13.1"}}
	if err := compat.CheckStartup(stored, false); err != nil {
		t.Fatalf("this build refuses its own mfa marker: %v", err)
	}
	known := compat.CoreMarkers()
	delete(known, MFAMarker)
	if err := extapi.CheckMarkers(stored, known); extapi.CodeOf(err) != extapi.ErrorStateTooNew {
		t.Fatalf("a build that does not know the mfa marker = %v, want %s", err, extapi.ErrorStateTooNew)
	}
	// A v1 build (knowing mfa@1 before migration 358) must also refuse mfa@2.
	v1Known := compat.CoreMarkers()
	v1Known[MFAMarker] = 1
	if err := extapi.CheckMarkers(stored, v1Known); extapi.CodeOf(err) != extapi.ErrorStateTooNew {
		t.Fatalf("a v1 build opening an mfa@2 database = %v, want %s", err, extapi.ErrorStateTooNew)
	}
}

// Migration 358 creates mfa_recovery_codes with tenant CHECK + composite unique
// index, adds purpose defaulting to 'verify' on existing mfa_challenges rows,
// is idempotent, and rolls back cleanly on failure.
func TestMFARecoveryMigration358SchemaIdempotencyAndRollback(t *testing.T) {
	db, _ := mfaFactorsDB(t)
	m319 := migrationByName(t, "mfa")
	m358 := migrationByName(t, "mfa_recovery_codes_and_enrollment")
	if m358.Version != 358 {
		t.Fatalf("mfa_recovery_codes_and_enrollment version = %d, want 358", m358.Version)
	}
	if err := migrateDB(db, []migration{m319}); err != nil {
		t.Fatal(err)
	}
	// Seed a pre-358 challenge row to verify the DEFAULT 'verify' column addition.
	if err := db.Exec(`INSERT INTO mfa_challenges (tenant_id, user_id, token_hash, attempts, created_at, expires_at) VALUES (1, 7, 'pre358hash', 0, '2026-01-01', '2026-01-02')`).Error; err != nil {
		t.Fatal(err)
	}

	// Failure inside migration 358 rolls back the new table, column, and marker bump.
	failing := m358
	failing.Apply = func(tx *gorm.DB) error {
		if err := m358.Apply(tx); err != nil {
			return err
		}
		return fmt.Errorf("injected 358 failure")
	}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("injected 358 failure did not fail")
	}
	if db.Migrator().HasTable("mfa_recovery_codes") {
		t.Fatal("mfa_recovery_codes survived rollback")
	}
	if db.Migrator().HasColumn("mfa_challenges", "purpose") {
		t.Fatal("mfa_challenges.purpose survived rollback")
	}

	// Apply migration 358 cleanly and verify DDL, CHECK, default purpose, and idempotency.
	if err := migrateDB(db, []migration{m358}); err != nil {
		t.Fatal(err)
	}
	schema := mfaSchema(t, db)
	for _, want := range []string{
		"mfa_recovery_codes: CREATE TABLE `mfa_recovery_codes`",
		"CONSTRAINT `chk_mfa_recovery_codes_tenant_id` CHECK (tenant_id > 0)",
		"idx_mfa_recovery_codes_tenant_factor_hash: CREATE UNIQUE INDEX `idx_mfa_recovery_codes_tenant_factor_hash` ON `mfa_recovery_codes`(`tenant_id`,`factor_id`,`code_hash`)",
		"`purpose` text NOT NULL DEFAULT 'verify'",
	} {
		if !strings.Contains(schema, want) {
			t.Errorf("schema missing %q:\n%s", want, schema)
		}
	}
	var purpose string
	if err := db.Raw(`SELECT purpose FROM mfa_challenges WHERE token_hash = 'pre358hash'`).Scan(&purpose).Error; err != nil || purpose != MFAChallengePurposeVerify {
		t.Fatalf("pre-358 challenge purpose = %q err=%v, want %q", purpose, err, MFAChallengePurposeVerify)
	}
	if err := db.Exec(`INSERT INTO mfa_recovery_codes (factor_id, tenant_id, code_hash) VALUES (1, 0, 'badhash')`).Error; err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("recovery code without tenant = %v, want CHECK refusal", err)
	}
	if err := db.Transaction(addMFARecoveryCodesAndEnrollment); err != nil {
		t.Fatalf("second run of migration 358: %v", err)
	}
	if got := mfaSchema(t, db); got != schema {
		t.Fatalf("schema changed on second run:\n%s\nwant\n%s", got, schema)
	}
}
