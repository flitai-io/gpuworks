package store

import "gorm.io/gorm"

// addAppPlatformInference records on a deployment and a benchmark run which
// app instance created it through the platform API (ADR 0154); the account
// the instance acted for is the deployment's owner_account_id and the run's
// created_by, as for any other. Every existing deployment and run was
// created by no app.
// It runs again on the shape it made without changing it.
func addAppPlatformInference(db *gorm.DB) error {
	if db.Migrator().HasTable(&Deployment{}) {
		if !db.Migrator().HasColumn(&Deployment{}, "AppInstanceID") {
			if err := db.Migrator().AddColumn(&Deployment{}, "AppInstanceID"); err != nil {
				return err
			}
		}
		if err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_deployments_app_instance_id ON deployments(app_instance_id)`).Error; err != nil {
			return err
		}
	}
	if db.Migrator().HasTable(&BenchmarkRun{}) {
		if !db.Migrator().HasColumn(&BenchmarkRun{}, "AppInstanceID") {
			if err := db.Migrator().AddColumn(&BenchmarkRun{}, "AppInstanceID"); err != nil {
				return err
			}
		}
		if err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_benchmark_runs_app_instance_id ON benchmark_runs(app_instance_id)`).Error; err != nil {
			return err
		}
	}
	return nil
}
