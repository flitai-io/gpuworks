package store

import "gorm.io/gorm"

type instanceNVLinkColumns struct {
	NVLinkGrantActive   bool `gorm:"column:nvlink_grant_active;not null;default:false"`
	GPUCleanupConfirmed bool `gorm:"column:gpu_cleanup_confirmed;not null;default:false"`
}

func (instanceNVLinkColumns) TableName() string { return "instances" }

func migrateNVLinkGrants(db *gorm.DB) error {
	m := db.Migrator()
	if !m.HasTable(&instanceNVLinkColumns{}) {
		return nil
	}
	for _, field := range []string{"NVLinkGrantActive", "GPUCleanupConfirmed"} {
		if !m.HasColumn(&instanceNVLinkColumns{}, field) {
			if err := m.AddColumn(&instanceNVLinkColumns{}, field); err != nil {
				return err
			}
		}
	}
	return db.Exec("CREATE INDEX IF NOT EXISTS idx_instance_nvlink_active ON instances(node_id) WHERE nvlink_grant_active = 1").Error
}
