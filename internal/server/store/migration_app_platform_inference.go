package store

import "gorm.io/gorm"

// addAppPlatformInference records on a deployment and a benchmark run which
// app instance created it through the platform API (ADR 0122), and on a
// deployment the account the instance acted for (a benchmark run already
// has created_by). Every existing deployment and run was created by no app.
// It runs again on the shape it made without changing it.
func addAppPlatformInference(db *gorm.DB) error {
	if db.Migrator().HasTable(&Deployment{}) {
		for _, field := range []string{"AppInstanceID", "AppCreatedBy"} {
			if !db.Migrator().HasColumn(&Deployment{}, field) {
				if err := db.Migrator().AddColumn(&Deployment{}, field); err != nil {
					return err
				}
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
