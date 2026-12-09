package store

import (
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestGPUPhysicalFunctionMigration(t *testing.T) {
	open := func(name string) *gorm.DB {
		db, err := gorm.Open(sqlite.Open(memdb.DSN(t, name)), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("CREATE TABLE gpus (id INTEGER PRIMARY KEY, uuid TEXT)").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("INSERT INTO gpus (id, uuid) VALUES (1, 'before')").Error; err != nil {
			t.Fatal(err)
		}
		return db
	}
	m := migrationByVersion(t, 318)

	db := open("gpu-vf")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasColumn(&GPU{}, "PhysicalFunctionBDF") {
		t.Fatal("physical_function_bdf was not added")
	}
	var row struct {
		UUID                string
		PhysicalFunctionBDF string
	}
	if err := db.Raw("SELECT uuid, physical_function_bdf FROM gpus WHERE id = 1").Scan(&row).Error; err != nil || row.UUID != "before" || row.PhysicalFunctionBDF != "" {
		t.Fatalf("existing GPU = %+v err=%v, want unknown parent", row, err)
	}
	if err := db.Exec("INSERT INTO gpus (id, uuid) VALUES (2, 'after')").Error; err != nil {
		t.Fatalf("a row written without the column: %v", err)
	}
	var marker SchemaMigration
	if err := db.First(&marker, m.Version).Error; err != nil || marker.Name != "gpu_physical_function_bdf" {
		t.Fatalf("marker = %+v err=%v", marker, err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("not idempotent: %v", err)
	}
	if err := db.Exec("DELETE FROM schema_migrations WHERE version = ?", m.Version).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("rerun without marker: %v", err)
	}

	trial := open("gpu-vf-trial-upgrade")
	if err := trial.Exec("CREATE TABLE image_versions (id INTEGER PRIMARY KEY, image_ref TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	legacy := migration{Version: 302, Name: m.Name, Apply: func(tx *gorm.DB) error {
		return tx.Migrator().AddColumn(&GPU{}, "PhysicalFunctionBDF")
	}}
	if err := applyMigration(trial, legacy); err != nil {
		t.Fatal(err)
	}
	const parent = "0000:a5:00.0"
	if err := trial.Exec("UPDATE gpus SET physical_function_bdf = ? WHERE id = 1", parent).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(trial, []migration{migrationByVersion(t, 302), m}); err != nil {
		t.Fatal(err)
	}
	if !trial.Migrator().HasColumn(&Image{}, "DGPUSupported") {
		t.Fatal("the trial's migration 302 marker hid the image dGPU column")
	}
	if err := trial.Raw("SELECT uuid, physical_function_bdf FROM gpus WHERE id = 1").Scan(&row).Error; err != nil || row.PhysicalFunctionBDF != parent {
		t.Fatalf("trial GPU = %+v err=%v, want original parent", row, err)
	}

	rollback := open("gpu-vf-rollback")
	want := errors.New("injected physical_function_bdf failure")
	failing := migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return want
	}}
	if err := applyMigration(rollback, failing); !errors.Is(err, want) {
		t.Fatalf("error = %v", err)
	}
	if rollback.Migrator().HasColumn(&GPU{}, "PhysicalFunctionBDF") {
		t.Fatal("the column survived the failed migration")
	}
	var count int64
	if err := rollback.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("marker count = %d err=%v", count, err)
	}
	if err := migrateDB(rollback, []migration{m}); err != nil || !rollback.Migrator().HasColumn(&GPU{}, "PhysicalFunctionBDF") {
		t.Fatalf("restart after rollback: err=%v", err)
	}
}
