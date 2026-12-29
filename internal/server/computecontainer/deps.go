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

	// SavedImages are the images saved from the tenant's compute containers.
	SavedImages() ([]ccrow.SavedImage, error)
}

// TenantWrites are a request's writes of one tenant's rows, each recorded in
// its own transaction as the request's audit event (ADR 0104).
type TenantWrites interface {
	CreateComputeContainer(w ccrow.ComputeContainer, newVolume *ccrow.Volume, claim ccrow.Claim) (ccrow.ComputeContainer, error)
	StartComputeContainer(id string, claim ccrow.Claim) (ccrow.ComputeContainer, error)
	RestartComputeContainer(id string) (ccrow.ComputeContainer, error)
	StopComputeContainer(id, code, message string) (ccrow.ComputeContainer, error)
	DeleteComputeContainer(id string) (gone bool, err error)
	RequestComputeContainerSnapshot(id, name string) (ccrow.ComputeContainer, error)
	KeepComputeContainerUntil(id string, until *time.Time) (ccrow.ComputeContainer, error)

	AddComputeContainerPort(id string, p ccrow.Port) (ccrow.ComputeContainer, error)
	RemoveComputeContainerPort(id string, port int) (ccrow.ComputeContainer, error)
	SetComputeContainerPortVisibility(id string, port int, visibility string) (ccrow.ComputeContainer, error)

	SetComputeContainerQuota(userID uint, quota *ccrow.Quota) error

	CreateComputeContainerVolume(v ccrow.Volume) (ccrow.Volume, error)
	ResizeComputeContainerVolume(id string, limitBytes int64) error
	// TrashComputeContainerVolume puts a volume into the trash until purgeAt,
	// PurgeComputeContainerVolume deletes one for good,
	// RestoreComputeContainerVolume takes one out of the trash, under name when
	// not "".
	TrashComputeContainerVolume(id string, purgeAt time.Time) error
	PurgeComputeContainerVolume(id string) error
	RestoreComputeContainerVolume(id, name string) error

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
	NodeComputeContainersAcrossTenants(nodeID uint) (ccrow.NodeSet, error)
	ApplyComputeContainerReportAcrossTenants(r ccrow.Report) error
	// AdministratorSSHKeysAcrossTenants are the keys of the enabled
	// administrators: the site's under tenant 0, a tenant's under its ID.
	AdministratorSSHKeysAcrossTenants() (map[uint][]sshkeys.Key, error)
	// SetComputeContainersIdleAcrossTenants stores since when each compute
	// container is idle (nil: in use) in one transaction.
	SetComputeContainersIdleAcrossTenants(since map[string]*time.Time) error
	// AssignComputeContainerEntryPortsAcrossTenants gives the HTTP ports of running
	// compute containers that have none one of pool.
	AssignComputeContainerEntryPortsAcrossTenants(pool ccrow.PortRange, unserved []int) error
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
	// ImagePullPlan is where a node pulls an image from, in order.
	ImagePullPlan(nodeID uint, image string) ([]proto.ImagePullCandidate, error)
}

// Metrics measures cards.
type Metrics interface {
	// GPUPercent is the newest utilization since a time of every card of the
	// fleet, by node UUID and card number; a card without a sample has no
	// entry. One question for all nodes: it may go to every member of a
	// cluster.
	GPUPercent(ctx context.Context, since time.Time) (map[string]map[int]float64, error)
}
