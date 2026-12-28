package store

// ComputeContainerSharedDir is a directory of a storage offered to every
// compute container.
//
// Ownership: platform.
type ComputeContainerSharedDir struct {
	ID        uint   `gorm:"primaryKey"`
	Name      string `gorm:"size:64;not null"`
	StorageID uint   `gorm:"not null"`
	Rel       string `gorm:"size:512;not null"`
	ReadOnly  bool   `gorm:"not null"`
}

// UserComputeContainerQuota overrides the site's compute container quota for
// one account; no row means the site default. 0 is no limit.
//
// Ownership: tenant, from User.
type UserComputeContainerQuota struct {
	UserID               uint `gorm:"primaryKey;autoIncrement:false"`
	MaxCards             int  `gorm:"not null"`
	MaxComputeContainers int  `gorm:"not null"`
}

// TableName names the table; gorm would take "quota" for its own plural.
func (UserComputeContainerQuota) TableName() string { return "user_compute_container_quotas" }
