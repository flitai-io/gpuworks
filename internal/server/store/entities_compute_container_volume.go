package store

import (
	"time"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// ComputeContainerVolume is a data volume. NodeID is the node a volume of a local
// storage was first placed on, 0 on a shared storage or before that.
//
// Ownership: tenant.
type ComputeContainerVolume struct {
	ID        string   `gorm:"primaryKey;size:16"`
	TenantID  TenantID `gorm:"not null;check:tenant_id > 0"`
	UserID    uint     `gorm:"not null"`
	Name      string   `gorm:"size:64;not null"`
	StorageID uint     `gorm:"not null"`
	NodeID    uint     `gorm:"not null"`
	// Format is proto.ComputeContainerVolumeDirectory or Disk.
	Format     string `gorm:"size:16;not null"`
	LimitBytes int64  `gorm:"not null"`
	CreatedAt  time.Time
	UsedBytes  *int64
	MeasuredAt *time.Time
	Enforced   bool `gorm:"not null"`
	// State is a ccrow.VolumeState; PurgeAt is set while it is in the trash.
	State   ccrow.VolumeState `gorm:"not null"`
	PurgeAt *time.Time
}
