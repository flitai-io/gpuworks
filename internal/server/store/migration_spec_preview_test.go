package store

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestInferenceSpecRepairsStandalonePreviewMarkers(t *testing.T) {
	db, _ := mfaFactorsDB(t)
	if err := migrateDB(db, []migration{migrationByName(t, "mfa")}); err != nil {
		t.Fatal(err)
	}
	if err := dropColumns(db, "inference_specs", "multi_node", "pd_policy"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		version                 int
		preview, target, column string
	}{
		{320, "shared_model_removal_target", "inference_spec_multi_node", "MultiNode"},
		{321, "gpu_physical_function_bdf", "inference_spec_pd_policy", "PDPolicy"},
	} {
		m := migrationByName(t, tc.target)
		if m.Version != tc.version || repairableLegacyMigration(m, "unknown") {
			t.Fatalf("unsafe repair for %s", tc.target)
		}
		if err := db.Create(&SchemaMigration{Version: m.Version, Name: tc.preview}).Error; err != nil {
			t.Fatal(err)
		}
		check := func(name string, present bool) {
			t.Helper()
			var row SchemaMigration
			if err := db.First(&row, m.Version).Error; err != nil || row.Name != name {
				t.Fatalf("marker %d = %+v, want %s, err=%v", m.Version, row, name, err)
			}
			if db.Migrator().HasColumn(&InferenceSpecRow{}, tc.column) != present {
				t.Fatalf("%s present, want %v", tc.column, present)
			}
		}
		injected := errors.New("after adding inference spec column")
		fail := m
		fail.Apply = func(tx *gorm.DB) error {
			if err := m.Apply(tx); err != nil {
				return err
			}
			return injected
		}
		if err := migrateDB(db, []migration{fail}); !errors.Is(err, injected) {
			t.Fatalf("rollback %s: %v", m.Name, err)
		}
		check(tc.preview, false)
		for range 2 {
			if err := migrateDB(db, []migration{m}); err != nil {
				t.Fatal(err)
			}
			check(tc.target, true)
		}
	}
}
