package store

import "gorm.io/gorm"

// addComputeContainerSSHKeys adds which keys log in to which compute container.
// Those that exist keep the keys their owner has; administrators' keys, which
// opened every container until now, are in none until one adds its own.
func addComputeContainerSSHKeys(db *gorm.DB) error {
	if db.Migrator().HasTable("compute_container_ssh_keys") {
		return nil
	}
	for _, statement := range []string{
		"CREATE TABLE `compute_container_ssh_keys` (`compute_container_id` text NOT NULL,`ssh_key_id` integer NOT NULL," +
			"PRIMARY KEY (`compute_container_id`,`ssh_key_id`))",
		"CREATE INDEX `idx_compute_container_ssh_keys_key` ON `compute_container_ssh_keys`(`ssh_key_id`)",
		"INSERT INTO `compute_container_ssh_keys` (`compute_container_id`,`ssh_key_id`) " +
			"SELECT c.`id`, k.`id` FROM `compute_containers` c JOIN `user_ssh_keys` k ON k.`user_id` = c.`user_id` AND k.`tenant_id` = c.`tenant_id`",
		// It only served to find every administrator's keys.
		"DROP INDEX IF EXISTS `idx_users_admins`",
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}
