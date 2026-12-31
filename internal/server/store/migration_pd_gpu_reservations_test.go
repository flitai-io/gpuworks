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

// Migration 357 creates pd_gpu_reservations and its indexes idempotently,
// matches the GORM schema, upgrades cleanly from 356, uses indexes without
// full scans on hot queries, and rolls back cleanly on failure (ADR 0159).
func TestMigration357PDGPUReservations(t *testing.T) {
	m := migrationByName(t, "pd_gpu_reservations")
	if m.Version != 357 || LatestMigration(false) < m.Version {
		t.Fatalf("pd_gpu_reservations is migration %d, want 357 at or before head (%d)", m.Version, LatestMigration(false))
	}

	db := openBeforePDGPUReservations(t, "pd-gpu-res-357")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasTable(&PDGPUReservation{}) {
		t.Fatal("pd_gpu_reservations table missing after migration 357")
	}
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(&PDGPUReservation{}); err != nil {
		t.Fatal(err)
	}
	for _, col := range stmt.Schema.DBNames {
		if !db.Migrator().HasColumn(&PDGPUReservation{}, col) {
			t.Fatalf("pd_gpu_reservations.%s missing after migration 357", col)
		}
	}

	// Idempotent with and without marker.
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("rerun with marker: %v", err)
	}
	if err := db.Exec("DELETE FROM schema_migrations WHERE version = 357").Error; err != nil {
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

	// Upgrade from a real schema-356 database applies migration 357 cleanly.
	_, upDB := databaseThrough(t, 356)
	if err := migrateDB(upDB, []migration{m}); err != nil {
		t.Fatalf("upgrade 356 -> 357: %v", err)
	}
	if !upDB.Migrator().HasTable(&PDGPUReservation{}) {
		t.Fatal("upgrade 356 -> 357: pd_gpu_reservations missing")
	}

	// Failure inside migration 357 leaves neither table nor marker.
	rollback := openBeforePDGPUReservations(t, "pd-gpu-res-357-rollback")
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
		t.Fatal("pd_gpu_reservations table survived failed migration 357")
	}
	var count int64
	if err := rollback.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("marker count = %d err=%v, want 0", count, err)
	}
}
