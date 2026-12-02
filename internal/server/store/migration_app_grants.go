package store

import (
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/appspec"
)

// addAppGrants replaces the apps' trusted switch with grants (app_grants):
// an app installed before grants keeps what an administrator allowed under
// the old rule. Trusted becomes the console_origin grant (when the file
// asks for it at all), and every other risky capability its file declares
// is granted, since the import that installed it accepted the file whole.
// A file that no longer parses gets console_origin alone when it was
// trusted; the next import replaces its grants. The trusted column is then
// dropped: whether an app's pages are on the console's origin is derived
// from its grant. It runs again on the shape it made without changing it.
func addAppGrants(db *gorm.DB) error {
	if err := db.AutoMigrate(&AppGrant{}); err != nil {
		return err
	}
	if !db.Migrator().HasTable("apps") || !db.Migrator().HasColumn("apps", "trusted") {
		return nil
	}
	var rows []installedAppV259
	if err := db.Order("name").Find(&rows).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, row := range rows {
		for _, capability := range grantsBeforeGrants(row) {
			if err := db.Exec(`INSERT INTO app_grants (app, capability, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
				row.Name, capability, now).Error; err != nil {
				return err
			}
		}
	}
	return db.Exec(`ALTER TABLE apps DROP COLUMN trusted`).Error
}

// grantsBeforeGrants are the grants an app installed under the trusted
// switch holds: every risky capability its file declares, console_origin
// only when it was trusted.
func grantsBeforeGrants(row installedAppV259) []string {
	spec, problems := appspec.Parse([]byte(row.Compose))
	if len(problems) > 0 {
		if row.Trusted {
			return []string{appspec.CapConsoleOrigin}
		}
		return nil
	}
	var out []string
	for _, capability := range spec.RiskyCapabilities() {
		if capability == appspec.CapConsoleOrigin && !row.Trusted {
			continue
		}
		out = append(out, capability)
	}
	return out
}

// addAppJobRunOrigin records how each run was created and in which group:
// created_via (every existing run was created through the management API,
// the default), created_by (unknown for them: 0) and group_name (none),
// with the index that lists one group of an instance newest first.
func addAppJobRunOrigin(db *gorm.DB) error {
	if !db.Migrator().HasTable("app_job_runs") {
		return nil
	}
	for _, field := range []string{"CreatedVia", "CreatedBy", "GroupName"} {
		if db.Migrator().HasColumn(&AppJobRun{}, field) {
			continue
		}
		if err := db.Migrator().AddColumn(&AppJobRun{}, field); err != nil {
			return err
		}
	}
	return db.Exec(`CREATE INDEX IF NOT EXISTS idx_app_job_runs_group ON app_job_runs(instance_id, group_name, created_at, id)`).Error
}

// addAppJobRunResults creates the tables of job runs' result files. They
// are new, so nothing is backfilled: runs that ended before have none.
func addAppJobRunResults(db *gorm.DB) error {
	return db.AutoMigrate(&AppJobRunResult{}, &AppJobRunCheck{}, &AppJobRunCheckValue{})
}
