package store

import "gorm.io/gorm"

func migrateNVLinkGrants(db *gorm.DB) error {
	m := db.Migrator()
	if !m.HasTable(&Instance{}) {
		return nil
	}
	for _, field := range []string{"NVLinkGrantActive", "GPUCleanupConfirmed"} {
		if !m.HasColumn(&Instance{}, field) {
			if err := m.AddColumn(&Instance{}, field); err != nil {
				return err
			}
		}
	}
	return db.Exec("CREATE INDEX IF NOT EXISTS idx_instance_nvlink_active ON instances(node_id) WHERE nvlink_grant_active = 1").Error
}
