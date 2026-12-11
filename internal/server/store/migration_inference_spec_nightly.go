package store

import "gorm.io/gorm"

func addInferenceSpecNightlyVersion(db *gorm.DB) error {
	if db.Migrator().HasColumn(&InferenceSpecRow{}, "NightlyVersion") {
		return nil
	}
	return db.Migrator().AddColumn(&InferenceSpecRow{}, "NightlyVersion")
}
