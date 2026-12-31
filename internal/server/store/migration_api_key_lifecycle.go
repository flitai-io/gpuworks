package store

import "gorm.io/gorm"

// RetiredAPIKeyPrefix reserves an old prefix so it never selects another key.
// No key, owner or tenant mapping is kept here.
//
// Ownership: platform.
type RetiredAPIKeyPrefix struct {
	Digest []byte `gorm:"primaryKey;not null"`
}

func addAPIKeyLifecycle(db *gorm.DB) error {
	m := db.Migrator()
	if m.HasTable(&APIKey{}) && !m.HasColumn(&APIKey{}, "RevokedByOwner") {
		if err := m.AddColumn(&APIKey{}, "RevokedByOwner"); err != nil {
			return err
		}
	}
	if m.HasTable(&RetiredAPIKeyPrefix{}) {
		return nil
	}
	return m.CreateTable(&RetiredAPIKeyPrefix{})
}

// Keep this step separate so keys with lifecycle metadata also gain a version.
func addAPIKeySecretVersion(db *gorm.DB) error {
	m := db.Migrator()
	if !m.HasTable(&APIKey{}) || m.HasColumn(&APIKey{}, "SecretVersion") {
		return nil
	}
	return m.AddColumn(&APIKey{}, "SecretVersion")
}
