package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func computeContainerTables(t *testing.T, db *gorm.DB) []string {
	t.Helper()
	var names []string
	if err := db.Raw(`SELECT name FROM sqlite_schema WHERE type = 'table' AND (name LIKE 'compute_container%' OR name IN ('card_claims', 'user_ssh_keys', 'user_compute_container_quotas')) ORDER BY name`).Scan(&names).Error; err != nil {
		t.Fatal(err)
	}
	return names
}

func TestMigration341(t *testing.T) {
	db := openTestSQLiteFile(t, filepath.Join(t.TempDir(), "gpuworks.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	var through []migration
	var last migration
	for _, m := range migrations {
		if m.Version <= 340 {
			through = append(through, m)
		}
		if m.Version == 341 {
			last = m
		}
	}
	if err := migrateDB(db, through); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO tenants (id, slug, name, created_at) VALUES (2, 'acme', 'Acme', '2026-12-01 03:04:05')`).Error; err != nil {
		t.Fatal(err)
	}
	if got := computeContainerTables(t, db); len(got) != 0 {
		t.Fatalf("tables at 340: %v", got)
	}
	marked := func() (n int64) {
		if err := db.Model(&SchemaMigration{}).Where("version = 341").Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}

	failing := last
	broken := errors.New("disk full")
	failing.Apply = func(tx *gorm.DB) error {
		if err := last.Apply(tx); err != nil {
			return err
		}
		return broken
	}
	if err := migrateDB(db, append(slices.Clone(through), failing)); !errors.Is(err, broken) {
		t.Fatalf("failing migration = %v", err)
	}
	if got := computeContainerTables(t, db); len(got) != 0 || marked() != 0 {
		t.Fatalf("after the failure: tables %v, %d markers", got, marked())
	}

	full := append(slices.Clone(through), last)
	for range 2 {
		if err := migrateDB(db, full); err != nil {
			t.Fatal(err)
		}
	}
	if err := last.Apply(db); err != nil {
		t.Fatalf("applying again: %v", err)
	}
	want := []string{"card_claims", "compute_container_args", "compute_container_bound_cards",
		"compute_container_envs", "compute_container_images", "compute_container_mounts", "compute_container_ports", "compute_container_shared_dirs", "compute_container_volumes", "compute_containers",
		"user_compute_container_quotas", "user_ssh_keys"}
	if got := computeContainerTables(t, db); !slices.Equal(got, want) || marked() != 1 {
		t.Fatalf("tables %v, %d markers", got, marked())
	}
	var name string
	if err := db.Raw(`SELECT name FROM tenants WHERE id = 2`).Scan(&name).Error; err != nil || name != "Acme" {
		t.Fatalf("data from 340: %q, %v", name, err)
	}
	// The columns later migrations add are their own.
	for _, later := range []func(*gorm.DB) error{addComputeContainerSizeAndImageDeletion, addComputeContainerRunProgram, addComputeContainerSSHKeys, addComputeContainerVolumeFormat, addComputeContainerMoves, addComputeContainerPortPassword, addComputeContainerImagePush, addComputeContainerNetworks, addComputeContainerPrivileged, addComputeContainerSets} {
		if err := later(db); err != nil {
			t.Fatal(err)
		}
	}
	for _, model := range []any{&ComputeContainer{}, &ComputeContainerArg{}, &ComputeContainerEnv{}, ComputeContainerEnv{}, &ComputeContainerSetEnv{}, &ComputeContainerMount{}, &ComputeContainerPort{}, &ComputeContainerBoundCard{},
		&CardClaim{}, &ComputeContainerVolume{}, &ComputeContainerImage{}, &UserSSHKey{}, &ComputeContainerSSHKey{}, &ComputeContainerNetwork{}, &ComputeContainerSharedDir{}, &UserComputeContainerQuota{}} {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(model); err != nil {
			t.Fatal(err)
		}
		for _, field := range stmt.Schema.DBNames {
			if !db.Migrator().HasColumn(model, field) {
				t.Errorf("%s has no column %s", stmt.Schema.Table, field)
			}
		}
	}
}
