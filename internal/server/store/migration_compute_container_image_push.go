package store

import (
	"fmt"

	"gorm.io/gorm"
)

// addComputeContainerImagePush adds where a saved image is pushed to and how
// that went; those that exist were never pushed.
func addComputeContainerImagePush(db *gorm.DB) error {
	for _, column := range []string{"registry_ref", "push_state", "push_message"} {
		if db.Migrator().HasColumn("compute_container_images", column) {
			continue
		}
		if err := db.Exec(fmt.Sprintf("ALTER TABLE `compute_container_images` ADD COLUMN `%s` text NOT NULL DEFAULT ''", column)).Error; err != nil {
			return err
		}
	}
	return nil
}
