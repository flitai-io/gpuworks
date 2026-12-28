package proto

import (
	"path"
	"regexp"
)

// A data volume is one directory of a storage, named by the volume's ID, in
// one of two places below StorageMetaDir: where containers mount it, or the
// trash of deleted volumes. Only these two functions say where.
const (
	computeContainerVolumesDir     = "volumes"
	computeContainerVolumeTrashDir = "volumes-trash"
)

// ComputeContainerVolumeRel is where containers mount volume id from, relative to
// the storage root.
func ComputeContainerVolumeRel(id string) string {
	return path.Join(StorageMetaDir, computeContainerVolumesDir, id)
}

// ComputeContainerVolumeTrashRel is where volume id lies while it is in the trash.
// It is not StorageTrashDir, which the agents empty by age: when a volume is
// erased is the server's decision alone.
func ComputeContainerVolumeTrashRel(id string) string {
	return path.Join(StorageMetaDir, computeContainerVolumeTrashDir, id)
}

// computeContainerVolumeIDPattern is a data volume's ID: "vol-" + 12 lowercase hex.
var computeContainerVolumeIDPattern = regexp.MustCompile(`^vol-[0-9a-f]{12}$`)

// ValidComputeContainerVolumeID reports whether id is a well-formed volume ID. An
// agent touches no directory for anything else.
func ValidComputeContainerVolumeID(id string) bool {
	return computeContainerVolumeIDPattern.MatchString(id)
}

// RPCComputeContainerVolumeFiles brings the files of a data volume to where the
// server wants them. It names the volume and never a path, and asking again
// is harmless.
const RPCComputeContainerVolumeFiles = "compute_container.volume.files"

// Where the server wants a volume's files.
const (
	ComputeContainerVolumeInPlace = "in_place" // back from the trash
	ComputeContainerVolumeInTrash = "in_trash"
	ComputeContainerVolumeErased  = "erased" // from either place, for good
)

// ComputeContainerVolumeFilesParams names the volume and the place.
type ComputeContainerVolumeFilesParams struct {
	StorageID uint   `json:"storage_id"`
	VolumeID  string `json:"volume_id"`
	Want      string `json:"want"`
}

// ComputeContainerVolumeFilesResult says whether the files are there now; a volume
// of many files is erased in the background, and the server asks again.
type ComputeContainerVolumeFilesResult struct {
	Done bool `json:"done"`
}
