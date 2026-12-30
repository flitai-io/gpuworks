package store

import "gorm.io/gorm"

// addComputeContainerNetworks adds what one compute container reaches. Those
// that exist go on as the site's policy says.
func addComputeContainerNetworks(db *gorm.DB) error {
	if !db.Migrator().HasColumn("compute_containers", "network_mode") {
		if err := db.Exec("ALTER TABLE `compute_containers` ADD COLUMN `network_mode` text NOT NULL DEFAULT ''").Error; err != nil {
			return err
		}
	}
	return db.Exec("CREATE TABLE IF NOT EXISTS `compute_container_networks` (`compute_container_id` text NOT NULL,`list` text NOT NULL,`pos` integer NOT NULL," +
		"`prefix` text NOT NULL,PRIMARY KEY (`compute_container_id`,`list`,`pos`))").Error
}
