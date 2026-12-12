package store

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestNightlyPublicationMigrationPreservesOlderSpecs(t *testing.T) {
	s := newTestStore(t)
	t.Cleanup(func() { _ = s.Close() })
	m := migrationByName(t, "inference_spec_nightly_version")
	model := InferenceModel{ModelID: "org/before-nightly", Source: "upstream"}
	if err := s.db.Create(&model).Error; err != nil {
		t.Fatal(err)
	}
	spec := InferenceSpecRow{ModelID: model.ID, Name: "existing", Source: "upstream"}
	if err := s.db.Create(&spec).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec("ALTER TABLE inference_specs DROP COLUMN nightly_version").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec("DELETE FROM schema_migrations WHERE version = ?", m.Version).Error; err != nil {
		t.Fatal(err)
	}
	failed := m
	stop := errors.New("interrupted after adding publication")
	failed.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return stop
	}
	if err := applyMigration(s.db, failed); !errors.Is(err, stop) {
		t.Fatalf("interrupted migration: %v", err)
	}
	if s.db.Migrator().HasColumn(&InferenceSpecRow{}, "NightlyVersion") {
		t.Fatal("partial migration persisted")
	}
	for range 2 {
		if err := migrateDB(s.db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	var saved InferenceSpecRow
	if err := s.db.First(&saved, spec.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Name != spec.Name || saved.NightlyVersion != "" {
		t.Fatal("old spec changed or acquired a nightly origin")
	}
}

func TestCatalogOriginMigrationBackfillsOnlyNightlyImports(t *testing.T) {
	s := newTestStore(t)
	t.Cleanup(func() { _ = s.Close() })
	model := InferenceModel{ModelID: "org/publication", Source: "user"}
	if err := s.db.Create(&model).Error; err != nil {
		t.Fatal(err)
	}
	specs := []InferenceSpecRow{{ModelID: model.ID, Name: "local", Source: "user"}, {ModelID: model.ID, Name: "preview", Source: "user", NightlyVersion: "2026-12-11.c00324a9"}}
	if err := s.db.Create(&specs).Error; err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"catalog_channel", "catalog_version"} {
		if err := s.db.Migrator().DropColumn(&InferenceSpecRow{}, column); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := addInferenceSpecCatalogOrigin(s.db); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := s.InferenceModelByModelID(model.ModelID)
	if err != nil || len(saved.Specs) != 2 {
		t.Fatal("lost existing specs")
	}
	for _, spec := range saved.Specs {
		if spec.Name == "local" && (spec.CatalogChannel != "" || spec.CatalogVersion != "") {
			t.Fatal("local spec acquired a channel")
		}
		if spec.Name == "preview" && (spec.CatalogChannel != "nightly" || spec.CatalogVersion != specs[1].NightlyVersion) {
			t.Fatal("legacy origin lost")
		}
	}
}
