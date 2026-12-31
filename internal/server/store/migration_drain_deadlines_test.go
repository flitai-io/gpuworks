package store

import (
	"errors"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func openBeforeDrainDeadlines(t *testing.T, name string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(memdb.DSN(t, name)), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE instances (id INTEGER PRIMARY KEY, uuid TEXT, deployment_id INTEGER, state TEXT)`,
		`INSERT INTO instances (id, uuid, deployment_id, state) VALUES (1, 'old-draining', 1, 'draining')`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// Migration 356 adds drain_started_at and drain_deadline to instances
// idempotently, keeps existing rows NULL, upgrades cleanly from schema 355,
// and rolls back cleanly on failure (ADR 0159).
func TestMigration356InstanceDrainDeadlines(t *testing.T) {
	m := migrationByName(t, "instance_drain_deadlines")
	if m.Version != 356 || LatestMigration(false) < m.Version {
		t.Fatalf("instance_drain_deadlines is migration %d, want 356 at or before head (%d)", m.Version, LatestMigration(false))
	}

	db := openBeforeDrainDeadlines(t, "drain-deadlines-356")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"DrainStartedAt", "DrainDeadline"} {
		if !db.Migrator().HasColumn(&Instance{}, col) {
			t.Fatalf("instances.%s missing after migration 356", col)
		}
	}
	var row struct {
		DrainStartedAt *time.Time
		DrainDeadline  *time.Time
	}
	if err := db.Raw(`SELECT drain_started_at, drain_deadline FROM instances WHERE id = 1`).Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.DrainStartedAt != nil || row.DrainDeadline != nil {
		t.Fatalf("existing instance drain timestamps = %+v, want nil/nil", row)
	}

	// Idempotent with and without marker.
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("rerun with marker: %v", err)
	}
	if err := db.Exec("DELETE FROM schema_migrations WHERE version = 356").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("rerun without marker: %v", err)
	}

	// Upgrade from a real schema-355 database applies migration 356 cleanly.
	_, upDB := databaseThrough(t, 355)
	if err := migrateDB(upDB, []migration{m}); err != nil {
		t.Fatalf("upgrade 355 -> 356: %v", err)
	}
	for _, col := range []string{"DrainStartedAt", "DrainDeadline"} {
		if !upDB.Migrator().HasColumn(&Instance{}, col) {
			t.Fatalf("upgrade 355 -> 356: instances.%s missing", col)
		}
	}

	// Failure inside migration 356 leaves neither column nor marker.
	rollback := openBeforeDrainDeadlines(t, "drain-deadlines-356-rollback")
	want := errors.New("injected drain_deadlines failure")
	failing := migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return want
	}}
	if err := applyMigration(rollback, failing); !errors.Is(err, want) {
		t.Fatalf("failing migration error = %v, want %v", err, want)
	}
	for _, col := range []string{"DrainStartedAt", "DrainDeadline"} {
		if rollback.Migrator().HasColumn(&Instance{}, col) {
			t.Fatalf("instances.%s survived failed migration 356", col)
		}
	}
	var count int64
	if err := rollback.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("marker count = %d err=%v, want 0", count, err)
	}
}
