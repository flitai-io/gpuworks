package store

import (
	"encoding/json"
	"fmt"
	"slices"

	"gorm.io/gorm"
)

func addNVLinkGrants(db *gorm.DB) error {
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

// Older preview builds also stored the grant in a separate column. Preserve
// only outstanding grants: a stopped worker still has its original launch.
func migrateNVLinkGrants(db *gorm.DB) error {
	if err := addNVLinkGrants(db); err != nil {
		return err
	}
	if !db.Migrator().HasColumn(&Instance{}, "nvlink_cards") {
		return nil
	}
	var rows []struct {
		ID          uint
		Spec        string
		NVLinkCards string `gorm:"column:nvlink_cards"`
	}
	if err := db.Table("instances").Select("id, spec, nvlink_cards").
		Where("nvlink_cards <> ''").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var grant []string
		if err := json.Unmarshal([]byte(row.NVLinkCards), &grant); err != nil {
			return fmt.Errorf("read NVLink grant for instance %d: %w", row.ID, err)
		}
		inst := Instance{DesiredStateJSON: row.Spec}
		spec, err := inst.DesiredState()
		if err != nil {
			return err
		}
		if slices.Equal(grant, spec.NVLinkCards) {
			continue
		}
		spec.NVLinkCards = grant
		raw, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		if err := db.Model(&Instance{}).Where("id = ?", row.ID).UpdateColumn("spec", string(raw)).Error; err != nil {
			return err
		}
	}
	if err := db.Exec("UPDATE instances SET nvlink_grant_active = 1 WHERE nvlink_cards <> ''").Error; err != nil {
		return err
	}
	if err := db.Exec("DROP INDEX IF EXISTS idx_instance_nvlink_grant").Error; err != nil {
		return err
	}
	return dropColumn(db, "instances", "nvlink_cards")
}
