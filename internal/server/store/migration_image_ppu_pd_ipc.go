package store

import "gorm.io/gorm"

func migrateImagePPUPDIPC(db *gorm.DB) error {
	m := db.Migrator()
	if !m.HasTable(&Image{}) || m.HasColumn(&Image{}, "PPUPDIPC") {
		return nil
	}
	return m.AddColumn(&Image{}, "PPUPDIPC")
}
