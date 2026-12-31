package store

import "gorm.io/gorm"

// addComputeContainerSizeAndImageDeletion adds the CPU and memory a compute
// container's start asked for (0 is the site's own size), and the mark of a
// saved image that is being deleted.
func addComputeContainerSizeAndImageDeletion(db *gorm.DB) error {
	for _, c := range [][3]string{
		{"compute_containers", "want_cpu_millis", "integer NOT NULL DEFAULT 0"},
		{"compute_containers", "want_memory_bytes", "integer NOT NULL DEFAULT 0"},
		{"compute_container_images", "deleting", "numeric NOT NULL DEFAULT false"},
	} {
		if db.Migrator().HasColumn(c[0], c[1]) {
			continue
		}
		if err := db.Exec("ALTER TABLE `" + c[0] + "` ADD COLUMN `" + c[1] + "` " + c[2]).Error; err != nil {
			return err
		}
	}
	return db.Exec("CREATE INDEX IF NOT EXISTS `idx_compute_container_images_deleting` ON `compute_container_images`(`deleting`) WHERE deleting").Error
}
