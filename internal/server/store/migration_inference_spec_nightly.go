package store

import "gorm.io/gorm"

func addInferenceSpecNightlyVersion(db *gorm.DB) error {
	if db.Migrator().HasColumn(&InferenceSpecRow{}, "NightlyVersion") {
		return nil
	}
	return db.Migrator().AddColumn(&InferenceSpecRow{}, "NightlyVersion")
}

// The first picker recorded only a nightly version. Local and built-in specs
// have no such version and do not acquire a publication on upgrade.
func addInferenceSpecCatalogOrigin(db *gorm.DB) error {
	for _, field := range []string{"CatalogChannel", "CatalogVersion"} {
		if !db.Migrator().HasColumn(&InferenceSpecRow{}, field) {
			if err := db.Migrator().AddColumn(&InferenceSpecRow{}, field); err != nil {
				return err
			}
		}
	}
	return db.Exec("UPDATE inference_specs SET catalog_channel = 'nightly', catalog_version = nightly_version WHERE nightly_version <> '' AND COALESCE(catalog_channel, '') = ''").Error
}
