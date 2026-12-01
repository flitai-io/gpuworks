package store

import "gorm.io/gorm"

// addAppJobRuns creates app_job_runs, the runs of apps' jobs, with their
// parameters and cards. All three are new, so nothing is backfilled. A card
// is held by one run at a time: a partial unique index, created explicitly
// so the schema does not depend on how the ORM renders one; it also serves
// the ledger's read of a node's held cards.
func addAppJobRuns(db *gorm.DB) error {
	if err := db.AutoMigrate(&AppJobRun{}, &AppJobRunParam{}, &AppJobRunCard{}); err != nil {
		return err
	}
	return db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_app_job_run_cards_held ON app_job_run_cards(node_id, gpu_index) WHERE held`).Error
}
