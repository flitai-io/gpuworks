package store

import "gorm.io/gorm"

// addComputeContainerPortPassword adds the password a port may ask for; those
// that exist ask for none.
func addComputeContainerPortPassword(db *gorm.DB) error {
	if db.Migrator().HasColumn("compute_container_ports", "password_hash") {
		return nil
	}
	return db.Exec("ALTER TABLE `compute_container_ports` ADD COLUMN `password_hash` text NOT NULL DEFAULT ''").Error
}
