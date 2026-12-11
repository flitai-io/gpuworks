package store

import (
	"time"

	"gorm.io/gorm"
)

// addApps creates apps, the installed apps, and app_instances, their
// instances. Both are new, so nothing is backfilled. An assigned entry port
// is unique while 0 (none assigned) may repeat: a partial index, created
// explicitly so the schema does not depend on how the ORM renders one.
func addApps(db *gorm.DB) error {
	if err := db.AutoMigrate(&installedAppV259{}, &AppInstance{}); err != nil {
		return err
	}
	return db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_app_instances_entry_port ON app_instances(entry_port) WHERE entry_port > 0`).Error
}

// installedAppV259 is apps as migration 319 created it: with the trusted
// switch that migration 324 turns into grants and drops.
type installedAppV259 struct {
	Name      string `gorm:"primaryKey;size:40"`
	Source    string `gorm:"size:16;not null"`
	Trusted   bool   `gorm:"not null;default:false"`
	Compose   string `gorm:"not null"` // the compose file verbatim (*appspec.Spec); SQLite gives a string column type text
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (installedAppV259) TableName() string { return "apps" }
