package store

import "time"

// UserSSHKey is a public key an account registered. A key is unique per
// account, not across accounts (ADR 0094).
//
// Ownership: tenant.
type UserSSHKey struct {
	ID          uint     `gorm:"primaryKey"`
	TenantID    TenantID `gorm:"not null;check:tenant_id > 0"`
	UserID      uint     `gorm:"not null"`
	Name        string   `gorm:"size:64;not null"`
	PublicKey   string   `gorm:"size:8192;not null"`
	Fingerprint string   `gorm:"size:64;not null"`
	CreatedAt   time.Time
}

// TableName is user_ssh_keys.
func (UserSSHKey) TableName() string { return "user_ssh_keys" }
