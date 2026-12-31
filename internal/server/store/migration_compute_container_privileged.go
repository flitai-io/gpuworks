package store

import "gorm.io/gorm"

// addComputeContainerPrivileged adds whether a compute container is root on its
// node. None that exists is.
func addComputeContainerPrivileged(db *gorm.DB) error {
	if db.Migrator().HasColumn("compute_containers", "privileged") {
		return nil
	}
	return db.Exec("ALTER TABLE `compute_containers` ADD COLUMN `privileged` numeric NOT NULL DEFAULT false").Error
}
