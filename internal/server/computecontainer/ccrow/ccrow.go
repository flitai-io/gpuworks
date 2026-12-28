// Package ccrow is what the compute container service and the store say to each other
// about compute containers (ADR 0173): plain types, no I/O.
package ccrow

import (
	"errors"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// Bus topics of compute containers; the key is the compute container's ID.
// Every change goes out on Topic. One the node must be told of goes out on
// TopicDesired as well: a backlogged subscriber gets only the latest event of a
// topic and key, so on one topic a change of status could hide it.
const (
	Topic        = "compute_container"
	TopicDesired = "compute_container.desired"
)

// TopicVolumeFiles says that a data volume's files are to be moved or erased;
// the key is the volume's ID.
const TopicVolumeFiles = "compute_container_volume.files"

// Change reasons on Topic.
const (
	ChangeUpdated = "updated"
	// ChangeDeleted: its rows are gone.
	ChangeDeleted = "deleted"
)

// Port protocols and visibilities.
const (
	PortHTTP = "http"
	PortTCP  = "tcp"

	// VisibilityPublic: whoever reaches the address gets through, unless
	// the site turned public ports off. VisibilityPrivate: the owner and
	// administrators, signed in to the console.
	VisibilityPublic  = "public"
	VisibilityPrivate = "private"
)

// Mount kinds besides the data volume.
const (
	MountModel  = "model"
	MountShared = "shared"
)

// Mount binds a platform model or a shared directory, by RefID.
type Mount struct {
	Kind   string
	RefID  uint
	Target string
}

// Port is one declared port. EntryPort is its port of the entry pool while it
// is open there, 0 otherwise.
type Port struct {
	Port       int
	Name       string
	Protocol   string
	Visibility string
	EntryPort  int
}

// Env is one environment variable the user set.
type Env struct{ Name, Value string }

// Card is a card of a node.
type Card struct {
	Index int
	Ident string
}

// Want is the cards a start asks for: Model and Count on any node that is
// offered, narrowed by NodeID and, on that node, by the named Indexes. A zero
// Count asks for none.
//
// Vendor and Model must be the canonical names the nodes' cards carry, also
// when cards are named by Indexes: the queue is per vendor and model, so a
// waiter naming a card stands in line with those asking by model.
type Want struct {
	Vendor  string
	Model   string
	Count   int
	NodeID  uint
	Indexes []int
}

// Matches reports whether a card of vendor and model is of the kind w asks
// for. The service ranks nodes and the store claims cards by this one rule.
func (w Want) Matches(vendor, model string) bool {
	return (w.Vendor == "" || strings.EqualFold(w.Vendor, vendor)) &&
		(w.Model == "" || strings.EqualFold(w.Model, model))
}

// ComputeContainer is one compute container as the store keeps it.
type ComputeContainer struct {
	ID       string
	TenantID uint
	// UserID owns it: a name is unique among an owner's compute containers.
	UserID uint
	Name   string
	// NodeID is 0 until it was first placed. With a local volume it never
	// changes afterwards.
	NodeID   uint
	Template string
	Desired  string // proto.ComputeContainerDesired*
	State    string // proto.ComputeContainer*
	Code     string
	Message  string

	Generation int64
	Binding    int64
	Start      int64
	Created    bool

	Image      string
	Entrypoint []string
	Command    []string
	Env        []Env
	Mounts     []Mount
	Ports      []Port
	VolumeID   string
	SSHUser    string
	// WebPasswordHash as proto.ComputeContainerAccess.
	WebPasswordHash string

	CPUMillis   int64
	MemoryBytes int64
	ShmBytes    int64

	Want  Want
	Held  []Card // the cards it holds now
	Bound []Card // the cards its container was made with

	WaitSince    *time.Time
	WaitDeadline *time.Time
	// IdleSince is when it was last seen in use, nil while it is;
	// KeepUntil: the user put the idle stop off until then.
	IdleSince *time.Time
	KeepUntil *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
	StartedAt *time.Time
	StoppedAt *time.Time

	Snapshot Snapshot
}

// Snapshot is the last "save as image" of a compute container (Seq 0: none).
type Snapshot struct {
	Seq       int64
	Name      string
	State     string // proto.ComputeContainerSnapshot*
	Code      string
	Message   string
	SizeBytes int64
}

// Quota is what one owner may take; 0 is no limit.
type Quota struct {
	MaxCards             int
	MaxComputeContainers int
}

// Candidate is a node a claim may take cards on, in the order to try. The
// service filters and ranks them; the store only trusts itself about cards.
type Candidate struct {
	NodeID      uint
	CPUMillis   int64
	MemoryBytes int64
	ShmBytes    int64
}

// Claim asks for a compute container's cards. The store takes them on the first
// candidate that has them, or queues the compute container when Wait is set.
type Claim struct {
	Want       Want
	Candidates []Candidate
	Quota      Quota
	Wait       *time.Time
}

// Report is what a node saw of a compute container.
type Report struct {
	NodeID     uint
	ID         string
	State      string
	Generation int64
	Binding    int64
	Start      int64
	Container  bool
	Code       string
	Message    string
	Removed    bool
	Snapshot   *SnapshotReport
}

// SnapshotReport is a snapshot's outcome on the node.
type SnapshotReport struct {
	Seq       int64
	State     string
	Ref       string
	ImageID   string
	SizeBytes int64
	Code      string
	Message   string
}

// SharedDir is a directory of a storage administrators offer to every
// compute container.
type SharedDir struct {
	ID        uint
	Name      string // mounted at /shared/<Name>
	StorageID uint
	Rel       string
	ReadOnly  bool
}

// Errors of the store's methods.
var (
	ErrNotFound      = errors.New("no such compute container")
	ErrNameTaken     = errors.New("the owner has one of that name")
	ErrState         = errors.New("not in a state that allows this")
	ErrVolumeInUse   = errors.New("another compute container mounts the volume")
	ErrVolumeMissing = errors.New("no such volume")
	ErrQueueFull     = errors.New("too many compute containers wait for cards")
)

// MaxWaiting is how many compute containers may wait for cards at once
// (ErrQueueFull).
const MaxWaiting = 256

// BusyError: no candidate has the cards now. Ahead is how many earlier
// requests wait for the same kind of card.
type BusyError struct{ Ahead int }

func (e *BusyError) Error() string { return "no free cards" }

// Quota kinds of QuotaError.
const (
	QuotaCards             = "gpus"
	QuotaComputeContainers = "compute_containers"
)

// QuotaError: the owner would pass the quota.
type QuotaError struct {
	Kind              string
	Used, Want, Limit int
}

func (e *QuotaError) Error() string { return "quota exceeded: " + e.Kind }

// Filter narrows a list of compute containers; zero fields do not. Limit 0 is no
// limit.
type Filter struct {
	UserID uint
	State  string
	NodeID uint
	Offset int
	Limit  int
}

// NodeSet is what the bodies of a node's compute containers are made from.
type NodeSet struct {
	ComputeContainers []ComputeContainer
	Volumes           map[string]Volume      // by ID, those the compute containers mount
	Keys              map[uint][]sshkeys.Key // by owner
}

// PortRange are the ports First to Last; the zero value is none.
type PortRange struct{ First, Last int }

// SavedImage is an image a user saved from a compute container.
type SavedImage struct {
	ImageID uint // of the image catalog
	UserID  uint
	Ref     string
}
