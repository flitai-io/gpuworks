package store

import "gorm.io/gorm"

// addComputeContainerSets adds what makes a compute container a member of a set.
// None that exists is one.
func addComputeContainerSets(db *gorm.DB) error {
	for _, column := range []struct{ name, ddl string }{
		{"set_id", "text NOT NULL DEFAULT ''"}, {"set_module", "text NOT NULL DEFAULT ''"}, {"set_pos", "integer NOT NULL DEFAULT 0"},
		{"set_address", "text NOT NULL DEFAULT ''"}, {"set_rdma", "numeric NOT NULL DEFAULT false"},
	} {
		if db.Migrator().HasColumn("compute_containers", column.name) {
			continue
		}
		if err := db.Exec("ALTER TABLE `compute_containers` ADD COLUMN `" + column.name + "` " + column.ddl).Error; err != nil {
			return err
		}
	}
	for _, statement := range []string{
		"CREATE UNIQUE INDEX IF NOT EXISTS `idx_compute_containers_set` ON `compute_containers`(`set_id`,`set_pos`,`tenant_id`) WHERE set_id <> ''",
		"CREATE TABLE IF NOT EXISTS `compute_container_set_envs` (`compute_container_id` text NOT NULL,`pos` integer NOT NULL," +
			"`name` text NOT NULL,`value` text NOT NULL,PRIMARY KEY (`compute_container_id`,`pos`))",
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}
