package ccrow

import (
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// VolumeState is where a data volume is in its life. A deleted volume stays
// in the trash until PurgeAt and can be restored until then. A request moves
// it to a state that asks something of its files (Unsettled); once a node has
// done that it settles:
//
//	active ── delete ──> trashing ──> trashed
//	active <── restoring <── restore ── trashing, trashed
//	any but deleting ── delete for good, or PurgeAt ──> deleting ──> gone
type VolumeState string

const (
	VolumeActive    VolumeState = "active"
	VolumeTrashing  VolumeState = "trashing"
	VolumeTrashed   VolumeState = "trashed"
	VolumeRestoring VolumeState = "restoring"
	VolumeDeleting  VolumeState = "deleting"
)

// settledVolumes is what each unsettled state becomes once the files are where
// it wants them; a deleting volume has no next state, its row goes.
var settledVolumes = map[VolumeState]VolumeState{
	VolumeTrashing:  VolumeTrashed,
	VolumeRestoring: VolumeActive,
}

// Settled is the state after s once its files were moved, s itself when it
// waits for none.
func (s VolumeState) Settled() VolumeState {
	if next, ok := settledVolumes[s]; ok {
		return next
	}
	return s
}

// CanMount: a container may be given the volume, and its limit changed. Not
// while its files are still to come back.
func (s VolumeState) CanMount() bool { return s == VolumeActive }

// CanTrash: it can be put into the trash.
func (s VolumeState) CanTrash() bool { return s == VolumeActive || s == VolumeRestoring }

// CanRestore: it can be taken out of the trash.
func (s VolumeState) CanRestore() bool { return s == VolumeTrashing || s == VolumeTrashed }

// CanPurge: it can be deleted for good.
func (s VolumeState) CanPurge() bool { return s != VolumeDeleting }

// HoldsName: another volume of its owner cannot have its name. One in the
// trash gives its name up.
func (s VolumeState) HoldsName() bool { return s == VolumeActive || s == VolumeRestoring }

// Volume is a data volume. NodeID is 0 on a shared storage: whether it is
// local follows from the storage's type.
type Volume struct {
	ID        string // "vol-" + 12 hex; names the directory
	TenantID  uint
	UserID    uint
	Name      string
	StorageID uint
	NodeID    uint
	// Format is how the files are kept, proto.ComputeContainerVolume*, for as
	// long as the volume exists.
	Format     string
	LimitBytes int64
	CreatedAt  time.Time
	// The last measurement.
	UsedBytes  *int64
	MeasuredAt *time.Time
	Enforced   bool // its node says it cannot grow over LimitBytes
	State      VolumeState
	// PurgeAt is when it leaves the trash for good, nil unless it is there.
	// It is fixed when the volume is deleted, so a change of the site's
	// policy never erases early what somebody was told is kept.
	PurgeAt *time.Time
	// ComputeContainerID mounts it now, "" for none.
	ComputeContainerID string
}

// MinDiskBytes is the smallest volume that is a disk.
const MinDiskBytes = 1 << 30

// HoldsLimit: the volume cannot grow over its limit. A disk cannot from the
// start, before a node had it.
func (v Volume) HoldsLimit() bool {
	return v.Enforced || v.Format == proto.ComputeContainerVolumeDisk
}

// MinLimitBytes is the least the volume's limit can be changed to: a disk does
// not shrink. 0 also stands for no limit.
func (v Volume) MinLimitBytes() int64 {
	if v.Format == proto.ComputeContainerVolumeDisk {
		return v.LimitBytes
	}
	return 0
}
