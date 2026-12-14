package store

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/bus"
)

func TestTenantStateRepairsStandalonePreviewMarkers(t *testing.T) {
	m := migrationByName(t, "tenant_state")
	for _, preview := range []struct {
		name  string
		setup []string
		query string
		value string
	}{
		{
			name: "shared_model_removal_target",
			setup: []string{
				"ALTER TABLE model_files ADD COLUMN removal_node_id integer NOT NULL DEFAULT 0",
				"ALTER TABLE model_files ADD COLUMN removal_mount text NOT NULL DEFAULT ''",
				"INSERT INTO model_files (id, model_id, storage_id, path, state, removal_node_id, removal_mount) VALUES (1, 1, 1, 'weights', 'deleting', 7, 'preview-mount')",
			},
			query: "SELECT removal_node_id || '|' || removal_mount FROM model_files WHERE id = 1",
			value: "7|preview-mount",
		},
		{
			name: "gpu_physical_function_bdf",
			setup: []string{
				"ALTER TABLE gpus ADD COLUMN physical_function_bdf text",
				"INSERT INTO gpus (id, node_id, ident, physical_function_bdf) VALUES (1, 1, 'index:0', '0000:3b:00.0')",
			},
			query: "SELECT physical_function_bdf FROM gpus WHERE id = 1",
			value: "0000:3b:00.0",
		},
	} {
		t.Run(preview.name, func(t *testing.T) {
			db := tenantDatabaseAt317(t)
			// Older migrations use the current entities for some tables, so a
			// combined build may have the preview columns even at 317.
			// Give each fixture the columns its own preview actually wrote.
			if err := dropColumns(db, "model_files", "removal_node_id", "removal_mount"); err != nil {
				t.Fatal(err)
			}
			if err := dropColumns(db, "gpus", "physical_function_bdf"); err != nil {
				t.Fatal(err)
			}
			if err := applyMigration(db, migration{Version: m.Version, Name: preview.name, Apply: func(tx *gorm.DB) error {
				for _, stmt := range preview.setup {
					if err := tx.Exec(stmt).Error; err != nil {
						return err
					}
				}
				return nil
			}}); err != nil {
				t.Fatal(err)
			}
			if _, err := pendingMigrationsOf(db, migrations); !errors.Is(err, ErrSchemaIncompatible) {
				t.Fatalf("cluster accepted the preview marker: %v", err)
			}
			rows, schema := tenantRowsText(t, db), tenantSchema(t, db)
			injected := errors.New("after tenant state and account state marker")
			failing := m
			failing.Apply = func(tx *gorm.DB) error {
				if err := m.Apply(tx); err != nil {
					return err
				}
				return injected
			}
			if err := migrateDB(db, []migration{failing}); !errors.Is(err, injected) {
				t.Fatalf("expected preview repair to roll back: %v", err)
			}
			if got := tenantSchema(t, db); !maps.Equal(got, schema) {
				t.Fatalf("tenant schema changed on rollback: %v", got)
			}
			var marker SchemaMigration
			if err := db.First(&marker, m.Version).Error; err != nil || marker.Name != preview.name {
				t.Fatalf("migration marker after rollback = %+v, err = %v", marker, err)
			}
			if got := accountStatesMarkers(t, db); len(got) != 1 || got[0].Version != AccountStatesLockVersion {
				t.Fatalf("account_states after rollback = %+v", got)
			}
			var path string
			if err := db.Raw("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&path).Error; err != nil || path == "" {
				t.Fatalf("database path = %q, err = %v", path, err)
			}
			closeGorm(t, db)
			for range 2 {
				s, err := Open(path, bus.New())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = s.Close() })
				if pending, err := pendingMigrationsOf(s.db, migrations); pending != 0 || err != nil {
					t.Fatalf("schema after standalone startup: pending=%d, err=%v", pending, err)
				}
				assertTenantStateColumns(t, tenantSchema(t, s.db)["tenants"])
				assertTenantStateConstraints(t, s.db)
				if got := tenantRowsText(t, s.db); !slices.Equal(got, rows) {
					t.Fatalf("tenant rows changed: got %v, want %v", got, rows)
				}
				if got := accountStatesMarkers(t, s.db); len(got) != 1 || got[0].Version != AccountStatesTenantVersion {
					t.Fatalf("account_states after startup = %+v", got)
				}
				var value string
				if err := s.db.Raw(preview.query).Scan(&value).Error; err != nil || value != preview.value {
					t.Fatalf("preview value = %q, want %q, err = %v", value, preview.value, err)
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestTenantStateLeavesUnrecognizedMarker(t *testing.T) {
	db := tenantDatabaseAt317(t)
	m := migrationByName(t, "tenant_state")
	const other = "tenant_state_preview"
	if err := db.Create(&SchemaMigration{Version: m.Version, Name: other}).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	var marker SchemaMigration
	if err := db.First(&marker, m.Version).Error; err != nil || marker.Name != other || db.Migrator().HasColumn("tenants", "disable_reason") {
		t.Fatalf("unrecognized marker was repaired: %+v, err = %v", marker, err)
	}
}
