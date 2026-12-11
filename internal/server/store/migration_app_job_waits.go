package store

import "gorm.io/gorm"

// addAppJobRunWaits gives job runs what ADR 0149 adds: a wait for cards
// (the run's deadline, each rank's rule, and the partial indexes that list
// waiting runs oldest first and a node's waiting ranks), the job's cancel
// grace, an endpoint port per rank (held by a partial unique index while
// the rank has not ended), the latest progress of each rank with its
// metrics, and the models a run's parameters named. Every existing run
// keeps its course: no wait, the default grace, no endpoint, no progress,
// no model. It runs again on the shape it made without changing it.
func addAppJobRunWaits(db *gorm.DB) error {
	if !db.Migrator().HasTable("app_job_runs") {
		return nil
	}
	for _, field := range []string{"WaitDeadline", "CancelGraceSeconds"} {
		if !db.Migrator().HasColumn(&AppJobRun{}, field) {
			if err := db.Migrator().AddColumn(&AppJobRun{}, field); err != nil {
				return err
			}
		}
	}
	for _, field := range []string{"Rule", "RuleCount", "RuleEqualize", "EndpointPort",
		"ProgressStep", "ProgressTotal", "ProgressETASeconds", "ProgressMessageEN", "ProgressMessageZH", "ProgressAt"} {
		if !db.Migrator().HasColumn(&AppJobRunRank{}, field) {
			if err := db.Migrator().AddColumn(&AppJobRunRank{}, field); err != nil {
				return err
			}
		}
	}
	if err := db.AutoMigrate(&AppJobRunProgressMetric{}, &AppJobRunModel{}); err != nil {
		return err
	}
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_app_job_runs_waiting ON app_job_runs(created_at, id) WHERE state = 'waiting'`,
		`CREATE INDEX IF NOT EXISTS idx_app_job_run_ranks_waiting ON app_job_run_ranks(node_id, run_id) WHERE state = 'waiting'`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_app_job_run_ranks_endpoint ON app_job_run_ranks(node_id, endpoint_port) WHERE endpoint_port > 0 AND finished_at IS NULL`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

// addModelAppProvenance records on a model which app instance (and job
// run) registered it through the platform API. Every existing model was
// registered by no app.
func addModelAppProvenance(db *gorm.DB) error {
	if !db.Migrator().HasTable(&Model{}) {
		return nil
	}
	for _, field := range []string{"AppInstanceID", "AppJobRunID"} {
		if !db.Migrator().HasColumn(&Model{}, field) {
			if err := db.Migrator().AddColumn(&Model{}, field); err != nil {
				return err
			}
		}
	}
	return db.Exec(`CREATE INDEX IF NOT EXISTS idx_models_app_instance_id ON models(app_instance_id)`).Error
}
