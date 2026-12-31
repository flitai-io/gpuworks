package store

import "gorm.io/gorm"

// addComputeContainerVolumeFormat adds how a data volume keeps its files; those
// that exist are directories.
func addComputeContainerVolumeFormat(db *gorm.DB) error {
	if db.Migrator().HasColumn("compute_container_volumes", "format") {
		return nil
	}
	return db.Exec("ALTER TABLE `compute_container_volumes` ADD COLUMN `format` text NOT NULL DEFAULT 'directory'").Error
}
