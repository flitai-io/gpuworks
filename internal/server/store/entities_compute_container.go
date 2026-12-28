package store

import "time"

// Compute containers ("compute containers", ADR 0173). The tables are created by
// migration 341 from frozen DDL (migration_compute_containers.go); the tags here
// describe the same columns. What the service and the store say to each other
// is internal/server/computecontainer/ccrow.

// ComputeContainer is one compute container of an account.
//
// Ownership: tenant.
type ComputeContainer struct {
	// ID is "cc-" + 12 hex (proto.ValidComputeContainerID).
	ID       string   `gorm:"primaryKey;size:16"`
	TenantID TenantID `gorm:"not null;check:tenant_id > 0"`
	UserID   uint     `gorm:"not null"`
	Name     string   `gorm:"size:64;not null"`
	// NodeID is 0 until the compute container was first placed.
	NodeID   uint   `gorm:"not null"`
	Template string `gorm:"size:64;not null"`
	Desired  string `gorm:"size:16;not null"` // proto.ComputeContainerDesired*
	State    string `gorm:"size:16;not null"` // proto.ComputeContainer*
	Code     string `gorm:"size:64;not null"`
	// Message is the English fallback of Code.
	Message    string `gorm:"size:512;not null"`
	Generation int64  `gorm:"not null"`
	Binding    int64  `gorm:"not null"`
	StartSeq   int64  `gorm:"not null"`
	Created    bool   `gorm:"not null"`
	Image      string `gorm:"size:512;not null"`
	// VolumeID is the data volume it mounts, "" for none.
	VolumeID        string `gorm:"size:16;not null"`
	SSHUser         string `gorm:"column:ssh_user;size:32;not null"`
	WebPasswordHash string `gorm:"size:192;not null"`
	CPUMillis       int64  `gorm:"column:cpu_millis;not null"`
	MemoryBytes     int64  `gorm:"not null"`
	ShmBytes        int64  `gorm:"not null"`
	// What the last start asked for; the cards it named are the rows of
	// card_claims that are not held.
	WantVendor string `gorm:"size:32;not null"`
	WantModel  string `gorm:"size:128;not null"`
	WantCount  int    `gorm:"not null"`
	WantNodeID uint   `gorm:"not null"`
	// The wait for cards; WaitNodeID is the one node whose free cards the
	// waiter keeps from later requests, 0 for none. It cannot be derived:
	// the candidates come with each claim.
	WaitSince    *time.Time
	WaitDeadline *time.Time
	WaitNodeID   uint `gorm:"not null"`
	IdleSince    *time.Time
	KeepUntil    *time.Time
	CreatedAt    time.Time `gorm:"not null"`
	UpdatedAt    time.Time `gorm:"not null"`
	StartedAt    *time.Time
	StoppedAt    *time.Time
	// The last "save as image" (SnapshotSeq 0: none).
	SnapshotSeq       int64  `gorm:"not null"`
	SnapshotName      string `gorm:"size:128;not null"`
	SnapshotState     string `gorm:"size:16;not null"` // proto.ComputeContainerSnapshot*
	SnapshotCode      string `gorm:"size:64;not null"`
	SnapshotMessage   string `gorm:"size:512;not null"`
	SnapshotSizeBytes int64  `gorm:"not null"`
}

// The lists of ComputeContainerArg.List.
const (
	computeContainerEntrypoint = "entrypoint"
	computeContainerCommand    = "command"
)

// ComputeContainerArg is one argument of a compute container's entrypoint or command.
//
// Ownership: tenant, from ComputeContainer.
type ComputeContainerArg struct {
	ComputeContainerID string `gorm:"primaryKey;size:16"`
	List               string `gorm:"primaryKey;size:16"`
	Pos                int    `gorm:"primaryKey;autoIncrement:false"`
	Value              string `gorm:"size:4096;not null"`
}

// ComputeContainerEnv is one environment variable the user set.
//
// Ownership: tenant, from ComputeContainer.
type ComputeContainerEnv struct {
	ComputeContainerID string `gorm:"primaryKey;size:16"`
	Pos                int    `gorm:"primaryKey;autoIncrement:false"`
	Name               string `gorm:"size:256;not null"`
	Value              string `gorm:"size:4096;not null"`
}

// ComputeContainerMount is a platform model or shared directory mounted.
//
// Ownership: tenant, from ComputeContainer.
type ComputeContainerMount struct {
	ComputeContainerID string `gorm:"primaryKey;size:16"`
	Pos                int    `gorm:"primaryKey;autoIncrement:false"`
	Kind               string `gorm:"size:16;not null"` // ccrow.Mount*
	RefID              uint   `gorm:"not null"`
	Target             string `gorm:"size:512;not null"`
}

// ComputeContainerPort is one declared port.
//
// Ownership: tenant, from ComputeContainer.
type ComputeContainerPort struct {
	ComputeContainerID string `gorm:"primaryKey;size:16"`
	Port               int    `gorm:"primaryKey;autoIncrement:false"`
	Pos                int    `gorm:"not null"`
	Name               string `gorm:"size:64;not null"`
	Protocol           string `gorm:"size:8;not null"`
	Visibility         string `gorm:"size:16;not null"`
	// EntryPort is its port of the entry pool while open there, 0 otherwise.
	EntryPort int `gorm:"not null"`
}

// ComputeContainerBoundCard is a card the compute container's container was
// made with.
//
// Ownership: tenant, from ComputeContainer.
type ComputeContainerBoundCard struct {
	ComputeContainerID string `gorm:"primaryKey;size:16"`
	GPUIndex           int    `gorm:"column:gpu_index;primaryKey;autoIncrement:false"`
	Ident              string `gorm:"size:128;not null"`
}

// ComputeContainerImage is an image an account saved from a compute container:
// the image catalog row it is listed by, which lives on the node it was
// committed on.
//
// Ownership: tenant.
type ComputeContainerImage struct {
	ImageID  uint     `gorm:"primaryKey;autoIncrement:false"`
	TenantID TenantID `gorm:"not null;check:tenant_id > 0"`
	UserID   uint     `gorm:"not null"`
	// ComputeContainerID is the compute container it was saved from, which may
	// be gone.
	ComputeContainerID string    `gorm:"size:16;not null"`
	CreatedAt          time.Time `gorm:"not null"`
}
