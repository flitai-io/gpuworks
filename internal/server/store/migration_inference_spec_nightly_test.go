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

// Use the production migration runner, including the version marker, so an
// interrupted upgrade can be retried on the original database.
func TestTemplateLayoutAndOriginMigrationRecovery(t *testing.T) {
	for _, tc := range []struct {
		name    string
		columns []string
	}{
		{"inference_spec_multi_node", []string{"multi_node"}},
		{"inference_spec_pd_policy", []string{"pd_policy"}},
		{"inference_spec_catalog_origin", []string{"catalog_channel", "catalog_version"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t)
			t.Cleanup(func() { _ = s.Close() })
			m := migrationByName(t, tc.name)
			model := InferenceModel{ModelID: "org/upgrade", Source: "user"}
			if err := s.db.Create(&model).Error; err != nil {
				t.Fatal(err)
			}
			original := InferenceSpecRow{ModelID: model.ID, Source: "user", Name: "unchanged", NightlyVersion: "2026-12-11.c00324a9"}
			if err := s.db.Create(&original).Error; err != nil {
				t.Fatal(err)
			}
			for _, column := range tc.columns {
				if err := s.db.Migrator().DropColumn(&InferenceSpecRow{}, column); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.db.Delete(&SchemaMigration{}, "version = ?", m.Version).Error; err != nil {
				t.Fatal(err)
			}
			check := func(applied bool) {
				t.Helper()
				for _, field := range tc.columns {
					if s.db.Migrator().HasColumn(&InferenceSpecRow{}, field) != applied {
						t.Fatalf("wrong column state %s, applied=%t", field, applied)
					}
				}
				var rows []SchemaMigration
				if err := s.db.Where("version = ?", m.Version).Find(&rows).Error; err != nil {
					t.Fatal(err)
				}
				if applied && (len(rows) != 1 || rows[0].Name != m.Name) || !applied && len(rows) != 0 {
					t.Fatalf("wrong marker after applied=%t: %v", applied, rows)
				}
			}
			check(false)
			interrupted := m
			stop := errors.New("interrupted before recording version")
			interrupted.Apply = func(tx *gorm.DB) error {
				if err := m.Apply(tx); err != nil {
					return err
				}
				return stop
			}
			if err := applyMigration(s.db, interrupted); !errors.Is(err, stop) {
				t.Fatalf("expected interrupted migration: %v", err)
			}
			check(false)
			for range 2 {
				if err := migrateDB(s.db, []migration{m}); err != nil {
					t.Fatal(err)
				}
				check(true)
				var got InferenceSpecRow
				if err := s.db.First(&got, original.ID).Error; err != nil {
					t.Fatal(err)
				}
				if got.Name != original.Name || got.NightlyVersion != original.NightlyVersion || got.PDPolicy != nil || got.MultiNode != nil {
					t.Fatal("old spec changed during recovery")
				}
				if tc.name == "inference_spec_catalog_origin" && (got.CatalogChannel != "nightly" || got.CatalogVersion != original.NightlyVersion) {
					t.Fatal("failed to recover origin")
				}
			}
		})
	}
}
