package store

import "gorm.io/gorm"

// addComputeContainerRunProgram adds whether a compute container runs a
// program. Those that exist do: they were made to run their image's.
func addComputeContainerRunProgram(db *gorm.DB) error {
	if db.Migrator().HasColumn("compute_containers", "run_program") {
		return nil
	}
	return db.Exec("ALTER TABLE `compute_containers` ADD COLUMN `run_program` numeric NOT NULL DEFAULT true").Error
}
