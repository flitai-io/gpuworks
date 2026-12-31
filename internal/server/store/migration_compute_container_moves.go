package store

import "gorm.io/gorm"

// addComputeContainerMoves adds which compute container one takes the files of.
func addComputeContainerMoves(db *gorm.DB) error {
	if !db.Migrator().HasColumn("compute_containers", "moves_from") {
		if err := db.Exec("ALTER TABLE `compute_containers` ADD COLUMN `moves_from` text NOT NULL DEFAULT ''").Error; err != nil {
			return err
		}
	}
	return db.Exec("CREATE INDEX IF NOT EXISTS `idx_compute_containers_moves_from` ON `compute_containers`(`moves_from`) WHERE moves_from <> ''").Error
}
