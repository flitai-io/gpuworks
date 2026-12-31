package store

import "gorm.io/gorm"

// addInstanceDrainDeadlines adds drain_started_at and drain_deadline to
// instances (migration 356, ADR 0159). Existing rows stay NULL; the
// controller falls back to its in-memory clock and default drain limit for
// any row that entered draining before this migration.
func addInstanceDrainDeadlines(db *gorm.DB) error {
	if !db.Migrator().HasTable(&Instance{}) {
		return nil
	}
	for _, column := range []string{"DrainStartedAt", "DrainDeadline"} {
		if db.Migrator().HasColumn(&Instance{}, column) {
			continue
		}
		if err := db.Migrator().AddColumn(&Instance{}, column); err != nil {
			return err
		}
	}
	return nil
}
