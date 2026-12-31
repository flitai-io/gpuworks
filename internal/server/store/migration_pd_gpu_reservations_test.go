package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func openBeforePDGPUReservations(t *testing.T, name string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(memdb.DSN(t, name)), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	return db
}

// Migration 355 creates pd_gpu_reservations and its indexes idempotently,
// matches the GORM schema, upgrades cleanly from 354, uses indexes without
// full scans on hot queries, and rolls back cleanly on failure (ADR 0159).
func TestMigration355PDGPUReservations(t *testing.T) {
	m := migrationByName(t, "pd_gpu_reservations")
	if m.Version != 355 || LatestMigration(false) < m.Version {
		t.Fatalf("pd_gpu_reservations is migration %d, want 355 at or before head (%d)", m.Version, LatestMigration(false))
	}

	db := openBeforePDGPUReservations(t, "pd-gpu-res-355")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasTable(&PDGPUReservation{}) {
		t.Fatal("pd_gpu_reservations table missing after migration 355")
	}
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(&PDGPUReservation{}); err != nil {
		t.Fatal(err)
	}
	for _, col := range stmt.Schema.DBNames {
		if !db.Migrator().HasColumn(&PDGPUReservation{}, col) {
			t.Fatalf("pd_gpu_reservations.%s missing after migration 355", col)
		}
	}

	// Idempotent with and without marker.
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("rerun with marker: %v", err)
	}
	if err := db.Exec("DELETE FROM schema_migrations WHERE version = 355").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("rerun without marker: %v", err)
	}

	// Verify hot-path query uses an index (no full table scan / temp B-tree).
	var plans []struct {
		Detail string
	}
	if err := db.Raw(`EXPLAIN QUERY PLAN SELECT * FROM pd_gpu_reservations WHERE node_id = 1 AND expires_at > ?`, time.Now().UTC()).Scan(&plans).Error; err != nil {
		t.Fatal(err)
	}
	joined := ""
	for _, p := range plans {
		joined += p.Detail + " "
	}
	if !strings.Contains(joined, "idx_pd_gpu_res_") {
		t.Fatalf("query plan did not use pd_gpu_reservations index: %s", joined)
	}

	// Upgrade from a real schema-354 database applies migration 355 cleanly.
	_, upDB := databaseThrough(t, 354)
	if err := migrateDB(upDB, []migration{m}); err != nil {
		t.Fatalf("upgrade 354 -> 355: %v", err)
	}
	if !upDB.Migrator().HasTable(&PDGPUReservation{}) {
		t.Fatal("upgrade 354 -> 355: pd_gpu_reservations missing")
	}

	// Failure inside migration 355 leaves neither table nor marker.
	rollback := openBeforePDGPUReservations(t, "pd-gpu-res-355-rollback")
	want := errors.New("injected pd_gpu_reservations failure")
	failing := migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return want
	}}
	if err := applyMigration(rollback, failing); !errors.Is(err, want) {
		t.Fatalf("failing migration error = %v, want %v", err, want)
	}
	if rollback.Migrator().HasTable(&PDGPUReservation{}) {
		t.Fatal("pd_gpu_reservations table survived failed migration 355")
	}
	var count int64
	if err := rollback.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("marker count = %d err=%v, want 0", count, err)
	}
}
