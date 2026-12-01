package store

import "gorm.io/gorm"

// addApps creates apps, the installed apps, and app_instances, their
// instances. Both are new, so nothing is backfilled. An assigned entry port
// is unique while 0 (none assigned) may repeat: a partial index, created
// explicitly so the schema does not depend on how the ORM renders one.
func addApps(db *gorm.DB) error {
	if err := db.AutoMigrate(&InstalledApp{}, &AppInstance{}); err != nil {
		return err
	}
	return db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_app_instances_entry_port ON app_instances(entry_port) WHERE entry_port > 0`).Error
}
