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

// TopicFiles says that files on a node are to follow what became of their data
// volume or saved image; the key is its ID. The service hears of it, nobody else
// needs to.
const TopicFiles = "compute_container.files"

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
	// administrators, signed in to the console. VisibilityPassword: whoever
	// knows the port's password too, unless the site turned public ports off.
	VisibilityPublic   = "public"
	VisibilityPrivate  = "private"
	VisibilityPassword = "password"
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
	// PasswordHash (auth.HashPassword) is there for VisibilityPassword only.
	PasswordHash string
	EntryPort    int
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
	// Size is the CPU and memory asked for; a zero field is the site's own.
	Size Size
	// Machine asks for the whole of a node; the service then sets the rest.
	// Privileged narrows it to a node a privileged container may have, Set is
	// for the member of a set, whose module says which nodes are open to it.
	// The store reads none of the three.
	Machine, Privileged, Set bool
}

// Size is a compute container's CPU and memory.
type Size struct{ CPUMillis, MemoryBytes int64 }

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
	// NodeID is 0 until it was first placed. Once its container was created it
	// never changes: to be elsewhere it is moved (Move), which makes another.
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

	Image string
	// RunProgram as proto.ComputeContainer.
	RunProgram bool
	// Privileged: its container is root on the node, and has the node to
	// itself. It never changes.
	Privileged bool
	Entrypoint []string
	Command    []string
	Env        []Env
	Mounts     []Mount
	Ports      []Port
	// Reach is what it reaches, NetworkSite for what the site's others do.
	Reach Reach
	// Keys are the keys that log in to it over SSH: some of its owner's, and
	// those administrators added of their own.
	Keys     []sshkeys.Key
	VolumeID string
	SSHUser  string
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
	// WaitNodeID is the node it keeps cards on while it waits, 0 for none.
	WaitNodeID uint
	// IdleSince is when it was last seen in use, nil while it is;
	// KeepUntil: the user put the idle stop off until then.
	IdleSince *time.Time
	KeepUntil *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
	StartedAt *time.Time
	StoppedAt *time.Time

	Snapshot Snapshot

	// MovesFrom is the compute container this one takes the files of, "" once
	// it has them; MovingTo is the one that takes this one's now.
	MovesFrom string
	MovingTo  string

	// Set is its place in a set, nil for one that is by itself.
	Set *Member
}

// MaxName is how long the name of a compute container or a volume may be.
const MaxName = 63

// Move asks for a compute container like another on the node Want names, with
// copies of its files.
type Move struct {
	Name  string // "" for the other's with a number
	Want  Want
	Quota Quota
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
	// MaxVolumes and MaxSavedImages are the site's for everybody.
	MaxVolumes     int
	MaxSavedImages int
}

// Candidate is a node a claim may take cards on, in the order to try. The
// service filters and ranks them; the store only trusts itself about cards.
type Candidate struct {
	NodeID      uint
	CPUMillis   int64
	MemoryBytes int64
	ShmBytes    int64
	// NodeMemoryBytes is the most memory all compute containers on the node
	// may be given together. The claim adds up what the others have.
	NodeMemoryBytes int64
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
	ErrVolumeShrinks = errors.New("a volume that is a disk does not shrink")
	ErrImageMissing  = errors.New("no such saved image")
	ErrTooManyPorts  = errors.New("it declares as many ports as it may")
	ErrQueueFull     = errors.New("too many compute containers wait for cards")
)

// MaxPorts is how many ports a compute container may declare.
const MaxPorts = 20

// MaxWaiting is how many compute containers may wait for cards at once
// (ErrQueueFull).
const MaxWaiting = 256

// BusyError: no candidate has the cards now. Ahead is how many earlier
// requests wait for the same kind of card. Memory: a node has the cards, but
// its other compute containers leave too little memory.
type BusyError struct {
	Ahead  int
	Memory bool
}

func (e *BusyError) Error() string {
	if e.Memory {
		return "no node with free cards has the memory"
	}
	return "no free cards"
}

// Quota kinds of QuotaError.
const (
	QuotaCards             = "gpus"
	QuotaComputeContainers = "compute_containers"
	QuotaVolumes           = "volumes"
	QuotaSavedImages       = "saved_images"
	QuotaMachines          = "machines"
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
	States []string // any of them; none for all
	Search string   // contained in the name, the ID or the image
	NodeID uint
	// NotOf leaves out the members of these modules' sets. One that was replaced
	// is in none.
	NotOf  []string
	Offset int
	Limit  int
}

// NodeSet is what the bodies of a node's compute containers are made from.
type NodeSet struct {
	ComputeContainers []ComputeContainer
	Volumes           map[string]Volume // by ID, those the compute containers mount
}

// EntryPool are the server's ports First to Last, at which the declared ports of
// Protocol are reached. Those in Unserved lead nowhere and are given to none.
type EntryPool struct {
	Protocol    string
	First, Last int
	Unserved    []int
}

// SavedImage is an image a user saved from a compute container.
type SavedImage struct {
	ID                 uint // of the image catalog
	TenantID           uint
	UserID             uint
	ComputeContainerID string // it was saved from; may be gone
	Name               string
	Ref                string
	SizeBytes          int64
	NodeIDs            []uint // that hold it
	Deleting           bool   // no container may start from it; its files are still to go
	// RegistryRef is where it was last pushed or is being pushed to.
	RegistryRef string
	PushState   ImagePushState
	PushMessage string // why the push failed
	CreatedAt   time.Time
}

// ImagePushState is how the last push of a saved image to a registry went, ""
// for none.
type ImagePushState string

const (
	ImagePushing    ImagePushState = "pushing"
	ImagePushed     ImagePushState = "pushed"
	ImagePushFailed ImagePushState = "failed"
)

// PushTarget is what the image is called in repository, "" while it cannot be
// pushed there: it is being deleted or pushed, is there, or no node holds it.
func (i SavedImage) PushTarget(repository string) string {
	_, tag, _ := strings.Cut(i.Ref, ":")
	target := repository + ":" + tag
	if repository == "" || i.Deleting || len(i.NodeIDs) == 0 || i.PushState == ImagePushing || (i.PushState == ImagePushed && i.RegistryRef == target) {
		return ""
	}
	return target
}
