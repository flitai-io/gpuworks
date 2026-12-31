package computecontainer

import (
	"context"
	"encoding/json"
	"net"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// What the service needs from the rest of the server, each as narrow as its
// use. The composition root (app) provides them.

// TenantStore is one tenant's rows (*store.TenantStore), for reads and for what
// the platform does by itself: its writes append no audit event.
type TenantStore interface {
	ComputeContainer(id string) (ccrow.ComputeContainer, error)
	ComputeContainers(f ccrow.Filter) ([]ccrow.ComputeContainer, int64, error)
	ClaimWaitingComputeContainer(id string, claim ccrow.Claim) (ccrow.ComputeContainer, error)
	StopComputeContainer(id, code, message string) (ccrow.ComputeContainer, error)
	ClaimWaitingComputeContainerSet(set string, claim ccrow.SetClaim) error
	StopComputeContainerSet(set, code, message string) error
	// ArriveComputeContainer ends a move: the files are there. A nil claim
	// leaves it stopped.
	ArriveComputeContainer(id string, claim *ccrow.Claim) error
	FailComputeContainerMove(id, message string) error

	ComputeContainerQuota(userID uint) (ccrow.Quota, bool, error)
	ComputeContainerUsage(userID uint) (cards, computeContainers int, err error)

	ComputeContainerVolume(id string) (ccrow.Volume, error)
	ComputeContainerVolumes(userID uint) ([]ccrow.Volume, error)
	ComputeContainerVolumesByID(ids []string) ([]ccrow.Volume, error)
	RecordComputeContainerVolumeUsage(id string, usedBytes int64, enforced bool, at time.Time) error
	// SettleComputeContainerVolume notes that the files are where state wanted them;
	// a volume that is in another state by now is left alone.
	SettleComputeContainerVolume(id string, state ccrow.VolumeState) error
	RemoveComputeContainerVolume(id string) error

	SSHKeys(userID uint) ([]sshkeys.Key, error)

	// SavedImages are the images account userID saved from its compute
	// containers, those of all the tenant's accounts for 0.
	SavedImages(userID uint) ([]ccrow.SavedImage, error)
	// SavedImageInRegistry is where any node can pull saved image ref from, ""
	// for one that was not pushed.
	SavedImageInRegistry(ref string) (string, error)
	// EndSavedImagePush notes how a push went.
	EndSavedImagePush(id uint, target string, state ccrow.ImagePushState, message string) error
	// RemoveSavedImage forgets a saved image being deleted, once its files
	// are gone.
	RemoveSavedImage(id uint) error
}

// TenantWrites are a request's writes of one tenant's rows, each recorded in
// its own transaction as the request's audit event (ADR 0104).
type TenantWrites interface {
	CreateComputeContainer(w ccrow.ComputeContainer, newVolume *ccrow.Volume, claim ccrow.Claim) (ccrow.ComputeContainer, error)
	StartComputeContainer(id string, claim ccrow.Claim) (ccrow.ComputeContainer, error)
	MoveComputeContainer(id string, m ccrow.Move) (ccrow.ComputeContainer, error)
	// RetryComputeContainerMove may have the system disk saved again, within
	// most saved images.
	RetryComputeContainerMove(id string, most int) (ccrow.ComputeContainer, error)
	RestartComputeContainer(id string) (ccrow.ComputeContainer, error)
	StopComputeContainer(id, code, message string) (ccrow.ComputeContainer, error)
	DeleteComputeContainer(id string) (gone bool, err error)

	// CreateComputeContainerSet makes the members of a set, each with the volume
	// at its position in volumes unless that is nil. The changes of a set are one
	// transaction each.
	CreateComputeContainerSet(members []ccrow.ComputeContainer, volumes []*ccrow.Volume, maxVolumes int, claim ccrow.SetClaim) error
	StartComputeContainerSet(set string, claim ccrow.SetClaim) error
	ChangeComputeContainerSet(set string, order ccrow.SetOrder) error
	ReplaceComputeContainerSetMember(set string, r ccrow.Replacement) error

	// RequestComputeContainerSnapshot refuses the owner more than most saved
	// images (0: no limit); CreateComputeContainerVolume likewise volumes.
	RequestComputeContainerSnapshot(id, name string, most int) (ccrow.ComputeContainer, error)
	KeepComputeContainerUntil(id string, until *time.Time) (ccrow.ComputeContainer, error)

	AddComputeContainerPort(id string, p ccrow.Port) (ccrow.ComputeContainer, error)
	RemoveComputeContainerPort(id string, port int) (ccrow.ComputeContainer, error)
	SetComputeContainerPortVisibility(id string, port int, visibility, passwordHash string) (ccrow.ComputeContainer, error)

	// SetComputeContainerReach makes r what compute container id reaches.
	SetComputeContainerReach(id string, r ccrow.Reach) (ccrow.ComputeContainer, error)
	// SetComputeContainerSSHKeys makes ids those of the account's keys that log
	// in to the compute container; other accounts' stay.
	SetComputeContainerSSHKeys(id string, userID uint, ids []uint) (ccrow.ComputeContainer, error)

	SetComputeContainerQuota(userID uint, quota *ccrow.Quota) error

	CreateComputeContainerVolume(v ccrow.Volume, most int) (ccrow.Volume, error)
	ResizeComputeContainerVolume(id string, limitBytes int64) error
	// TrashComputeContainerVolume puts a volume into the trash until purgeAt,
	// PurgeComputeContainerVolume deletes one for good,
	// RestoreComputeContainerVolume takes one out of the trash, under name when
	// not "".
	TrashComputeContainerVolume(id string, purgeAt time.Time) error
	PurgeComputeContainerVolume(id string) error
	RestoreComputeContainerVolume(id, name string) error

	// DeleteSavedImage marks a saved image nothing refers to as being deleted.
	DeleteSavedImage(id uint) error
	// PushSavedImage asks for a saved image to be pushed to repository.
	PushSavedImage(id uint, repository string) error

	AddSSHKey(k sshkeys.Key) (sshkeys.Key, error)
	RemoveSSHKey(userID, id uint) error
}

// SiteWrites are a request's writes of the site's own settings, recorded
// likewise.
type SiteWrites interface {
	SetComputeContainerPolicy(p ccrow.Policy) error
	SaveComputeContainerSharedDir(d ccrow.SharedDir) (ccrow.SharedDir, error)
	DeleteComputeContainerSharedDir(id uint) error
}

// Store is the platform's rows and its views across tenants (*store.Store).
type Store interface {
	Fleet
	Names
	GetComputeContainerAcrossTenants(id string) (ccrow.ComputeContainer, error)
	ListComputeContainersAcrossTenants(f ccrow.Filter) ([]ccrow.ComputeContainer, int64, error)
	WaitingComputeContainersAcrossTenants() ([]ccrow.ComputeContainer, error)
	// ClaimableComputeContainersAcrossTenants are those of the waiting compute
	// containers claims is keyed by whose claim would do something now.
	ClaimableComputeContainersAcrossTenants(claims map[string]ccrow.Claim) (map[string]bool, error)
	RunningComputeContainersAcrossTenants() ([]ccrow.ComputeContainer, error)
	// MovingComputeContainersAcrossTenants are those that take another's files.
	MovingComputeContainersAcrossTenants() ([]ccrow.ComputeContainer, error)
	NodeComputeContainersAcrossTenants(nodeID uint) (ccrow.NodeSet, error)
	// SetMembersAcrossTenants are the members of sets, by set, in their order.
	SetMembersAcrossTenants(sets []string) (map[string][]ccrow.ComputeContainer, error)
	// SetsAcrossTenants are the sets of module that have members.
	SetsAcrossTenants(module string) ([]string, error)
	// SetNodesAcrossTenants are the nodes with a container on their own network.
	SetNodesAcrossTenants() ([]uint, error)
	ApplyComputeContainerReportAcrossTenants(r ccrow.Report) error
	// SetComputeContainersIdleAcrossTenants stores since when each compute
	// container is idle (nil: in use) in one transaction.
	SetComputeContainersIdleAcrossTenants(since map[string]*time.Time) error
	// AssignComputeContainerEntryPortsAcrossTenants gives the ports of running
	// compute containers that have none a free one of pool.
	AssignComputeContainerEntryPortsAcrossTenants(pool ccrow.EntryPool) error
	SavedImagesAcrossTenants() ([]ccrow.SavedImage, error)
	// DeletingSavedImagesAcrossTenants are those whose files are to be removed.
	DeletingSavedImagesAcrossTenants() ([]ccrow.SavedImage, error)
	PushingSavedImagesAcrossTenants() ([]ccrow.SavedImage, error)
	// ImageReferenceCounts counts what refers to each image, by reference.
	ImageReferenceCounts(refs []string) (map[string]int, error)
	GetComputeContainerVolumeAcrossTenants(id string) (ccrow.Volume, error)
	ListComputeContainerVolumesAcrossTenants() ([]ccrow.Volume, error)
	// PurgeDueComputeContainerVolumesAcrossTenants marks what is in the trash past
	// its time as deleting.
	PurgeDueComputeContainerVolumesAcrossTenants(now time.Time) error
	// UnsettledComputeContainerVolumesAcrossTenants are the volumes whose files are
	// to be moved or erased.
	UnsettledComputeContainerVolumesAcrossTenants() ([]ccrow.Volume, error)

	ComputeContainerPolicy() ccrow.Policy
	ComputeContainerSharedDirs() ([]ccrow.SharedDir, error)
}

// Fleet is the site's nodes and what is on them, by node ID.
type Fleet interface {
	// ComputeContainerNodes reads the whole fleet. A card is free by the rule a
	// claim applies; the service keeps the answer for a moment.
	ComputeContainerNodes(ctx context.Context) ([]ccrow.Node, error)
	// NodesWithImage are the nodes that hold ref already.
	NodesWithImage(ref string) (map[uint]bool, error)
	// StorageReadyNodes are the nodes where a storage is ready.
	StorageReadyNodes(storageID uint) (map[uint]bool, error)
	// StorageRoomByNode is how many bytes a storage takes on each node before
	// its disk is down to the site's reserve, negative where it is below; a
	// node that did not measure it has no entry.
	StorageRoomByNode(storageID uint) (map[uint]int64, error)
	// ModelPathsByNode is where each node has a model ready to read.
	ModelPathsByNode(modelID uint) (map[uint]string, error)
}

// Names names what the rows refer to by ID; an unknown ID has no entry.
type Names interface {
	UserNamesAcrossTenants(ids []uint) (map[uint]string, error)
	ComputeContainerNodeNames(ids []uint) (map[uint]ccrow.NodeName, error)
	StorageNames(ids []uint) (map[uint]ccrow.StorageName, error)
	ModelNames(ids []uint) (map[uint]string, error)
}

// Nodes reaches the connected agents (the hub).
type Nodes interface {
	// HasCap: the node is connected and its agent has the capability.
	HasCap(nodeUUID, capability string) bool
	PushToNode(nodeUUID string, update proto.StateUpdate) error
	CallNode(ctx context.Context, nodeUUID, method string, params any) (json.RawMessage, error)
	// OpenComputeContainerTunnel connects to a TCP port inside a container, as seen
	// from inside it.
	OpenComputeContainerTunnel(ctx context.Context, nodeUUID, id string, port int) (net.Conn, error)
	// ImagePullPlan is where a node pulls an image from, in order; copies are
	// further references of the same image.
	ImagePullPlan(nodeID uint, image string, copies []string) ([]proto.ImagePullCandidate, error)
}

// Transfers copy between two connected nodes, directly or, where the site
// allows it, through the server. Each returns when the target has it all, and
// tells progress the bytes so far.
type Transfers interface {
	CopyImage(ctx context.Context, imageID uint, source, target string, progress func(bytes int64)) error
	CopyVolume(ctx context.Context, source, target string, from, to proto.ComputeContainerMount, progress func(bytes int64)) error
}

// Metrics measures cards.
type Metrics interface {
	// GPUPercent is the newest utilization since a time of every card of the
	// fleet, by node UUID and card number; a card without a sample has no
	// entry. One question for all nodes: it may go to every member of a
	// cluster.
	GPUPercent(ctx context.Context, since time.Time) (map[string]map[int]float64, error)
}
