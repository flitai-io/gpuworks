package store

import (
	"errors"
	"strings"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/bus"
)

func TestMFARepairsStandaloneGPUPreviewMarker(t *testing.T) {
	db, path := mfaFactorsDB(t)
	m := migrationByName(t, "mfa")
	const previewName = "gpu_physical_function_bdf"
	const bdf = "0000:3b:00.0"
	// Historical AutoMigrate may already add the BDF column in a build
	// containing the GPU change. Recreate the preview's own schema change.
	if err := dropColumns(db, "gpus", "physical_function_bdf"); err != nil {
		t.Fatal(err)
	}
	preview := migration{Version: 319, Name: previewName, Apply: func(tx *gorm.DB) error {
		if err := tx.Exec("ALTER TABLE gpus ADD COLUMN physical_function_bdf text").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO gpus (id, node_id, ident, physical_function_bdf) VALUES (1, 1, 'index:0', ?)", bdf).Error
	}}
	if err := applyMigration(db, preview); err != nil {
		t.Fatal(err)
	}
	if _, err := pendingMigrationsOf(db, migrations); !errors.Is(err, ErrSchemaIncompatible) {
		t.Fatalf("cluster accepted the preview marker: %v", err)
	}
	assertPreserved := func(db *gorm.DB, want319 string) {
		t.Helper()
		var marker SchemaMigration
		if err := db.First(&marker, 319).Error; err != nil || marker.Name != want319 {
			t.Fatalf("migration 319 = %+v, want %s, err = %v", marker, want319, err)
		}
		var tenantState SchemaMigration
		if err := db.First(&tenantState, 318).Error; err != nil || tenantState.Name != "tenant_state" {
			t.Fatalf("migration 318 = %+v, err = %v", tenantState, err)
		}
		var got string
		if err := db.Raw("SELECT physical_function_bdf FROM gpus WHERE id = 1").Scan(&got).Error; err != nil || got != bdf {
			t.Fatalf("GPU BDF = %q, want %q, err = %v", got, bdf, err)
		}
	}
	injected := errors.New("after MFA schema and core marker")
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}
	if err := migrateDB(db, []migration{failing}); !errors.Is(err, injected) {
		t.Fatalf("expected the preview repair to roll back: %v", err)
	}
	assertPreserved(db, previewName)
	var markers int64
	if err := db.Model(&PluginMarker{}).Where("name = ?", MFAMarker).Count(&markers).Error; err != nil || markers != 0 {
		t.Fatalf("MFA core markers after rollback = %d, err = %v", markers, err)
	}
	if schema := mfaSchema(t, db); schema != "" {
		t.Fatalf("MFA schema survived rollback:\n%s", schema)
	}

	var schema string
	for i := range 2 {
		s, err := Open(path, bus.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		assertPreserved(s.db, m.Name)
		if pending, err := pendingMigrationsOf(s.db, migrations); err != nil || pending != 0 {
			t.Fatalf("schema after standalone startup: pending=%d, err=%v", pending, err)
		}
		var core []PluginMarker
		if err := s.db.Where("name = ?", MFAMarker).Find(&core).Error; err != nil || len(core) != 1 || core[0].Version != MFAMarkerVersion {
			t.Fatalf("MFA core marker = %+v, err = %v", core, err)
		}
		got := mfaSchema(t, s.db)
		if i == 0 {
			schema = got
			for _, table := range []string{"mfa_factors", "mfa_totp_factors", "mfa_challenges"} {
				if !strings.Contains(schema, table+": CREATE TABLE") {
					t.Fatalf("missing %s in migrated MFA schema:\n%s", table, schema)
				}
			}
		}
		if got != schema {
			t.Fatalf("MFA schema changed on restart:\n%s\nwant:\n%s", got, schema)
		}
		if err := s.db.Exec(`INSERT INTO mfa_factors (tenant_id, user_id, method) VALUES (0, 7, 'totp')`).Error; err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
			t.Fatalf("MFA factor without a tenant: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
