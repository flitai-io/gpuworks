package approw

import (
	"errors"
	"time"
)

// Workspaces (ADR 0153): long-lived containers an app instance creates
// through the platform API, one node each, holding whole cards while they
// run. Their cards are rows of the one card-claim table job runs use
// (holder HolderWorkspace), so the ledger, placement and the instances'
// creation see them as they see a job run's.

// WorkspaceKey is the bus key (on Topic) of a workspace's change.
func WorkspaceKey(id string) string { return "workspace:" + id }

// Change reasons of a workspace on Topic (key WorkspaceKey).
const (
	// ChangeWorkspace: the workspace's desired state or body changed (a
	// create, start, stop, recreate, snapshot, delete): send it to its
	// node.
	ChangeWorkspace = "workspace"
	// ChangeWorkspaceStatus: what its node reported, or a state the server
	// set; cards may have been released.
	ChangeWorkspaceStatus = "workspace_status"
	// ChangeWorkspaceDeleted: the workspace's rows are gone.
	ChangeWorkspaceDeleted = "workspace_deleted"
)

// Card holders of the card-claim table (the holder of a claim row).
const (
	HolderJobRun    = "job_run"
	HolderWorkspace = "workspace"
)

// CardBusyWorkspace: a workspace holds the card (approw.NodeCard.Busy).
const CardBusyWorkspace = "workspace"

// CardHolder is who holds a card: Kind (Holder*) and the holder's ID (a
// job run's or a workspace's).
type CardHolder struct {
	Kind string
	ID   string
}

// Mount kinds of a workspace (WorkspaceMount.Kind).
const (
	MountData    = "data"
	MountModel   = "model"
	MountStorage = "storage"
)

// Port protocols of a workspace (WorkspacePort.Protocol).
const (
	PortHTTP = "http"
	PortTCP  = "tcp"
)

// Snapshot states (Workspace.SnapshotState).
const (
	SnapshotRunning   = "running"
	SnapshotSucceeded = "succeeded"
	SnapshotFailed    = "failed"
)

// WorkspaceMount is one mount of a workspace, as created. A data mount
// binds SourcePath of the instance's data directory (relative to it); a
// storage mount binds SourcePath (relative to the storage root) of a
// storage the app was granted; a model mount binds a platform model,
// read-only.
type WorkspaceMount struct {
	Kind       string
	SourcePath string
	StorageID  uint
	ModelID    uint
	Target     string
	ReadOnly   bool
}

// WorkspacePort is one declared port: Port inside the container, HostPort
// the node-loopback port it is published on (allocated by the platform
// from the app port range, reserved while the workspace exists), EntryPort
// the entry port of the pool serving an http port (0 until opened, and
// again once the workspace stops).
type WorkspacePort struct {
	Name      string
	Port      int
	Protocol  string
	HostPort  int
	EntryPort int
}

// WorkspaceEnv is one environment variable the request set.
type WorkspaceEnv struct {
	Name  string
	Value string
}

// WorkspaceLabel is one label the request set.
type WorkspaceLabel struct {
	Key   string
	Value string
}

// WorkspaceCards is how a workspace asks for cards when it starts: named
// indexes, or a rule (CardRuleCount with Count, CardRuleAllIdle), or none
// (both empty). Rule kinds are the job runs' (CardRule*).
type WorkspaceCards struct {
	Indexes   []int
	Rule      string
	RuleCount int
}

// None reports whether no card is asked for.
func (c WorkspaceCards) None() bool { return len(c.Indexes) == 0 && c.Rule == "" }

// Workspace is one workspace as the store keeps it.
type Workspace struct {
	ID          string
	InstanceID  string
	App         string
	Name        string
	Description string
	NodeID      uint
	// Desired is proto.WorkspaceDesired*; State the last observed or set
	// state (proto.Workspace*), Code and Message a failure's (or a stop
	// reason's) code and English detail.
	Desired string
	State   string
	Code    string
	Message string
	// Generation names the container (bumped by a recreate), Binding the
	// cards it was created with (bumped when a start claims a different
	// set); Created says the node reported this generation's container.
	Generation int64
	Binding    int64
	Created    bool
	// StartSeq counts the starts asked for (proto.AppWorkspace.Start).
	StartSeq int64

	Image      string
	Command    []string
	Args       []string
	Env        []WorkspaceEnv
	Labels     []WorkspaceLabel
	Mounts     []WorkspaceMount
	Ports      []WorkspacePort
	ShmBytes   int64
	User       string
	WorkingDir string
	// SSHUser is the user the ssh command logs in as.
	SSHUser string

	// Cards is how it asks for cards (the last request's); Held the cards
	// it holds now (empty while stopped), LastCards the cards it held last
	// (kept after a stop: the ones a start prefers).
	Cards     WorkspaceCards
	Held      []JobCard
	LastCards []int
	// WaitDeadline is set while it waits for cards (State waiting);
	// WaitSince is when that wait began: its place in the queue.
	WaitDeadline *time.Time
	WaitSince    *time.Time

	MaxLifetimeSeconds int
	CreatedVia         string
	CreatedBy          uint
	CreatedAt          time.Time
	UpdatedAt          time.Time
	StartedAt          *time.Time
	StoppedAt          *time.Time

	// Last activity through the platform: a terminal, a TCP tunnel, the
	// HTTP entry (each written at most once a minute).
	LastTerminalAt *time.Time
	LastTunnelAt   *time.Time
	LastHTTPAt     *time.Time

	// The last snapshot (Seq 0: none asked for yet).
	Snapshot WorkspaceSnapshot
}

// WorkspaceSnapshot is a workspace's last snapshot: asked for with Seq,
// committed to Ref, SnapshotState* with a failure's Code and Message, the
// image's size and catalog row once it succeeded.
type WorkspaceSnapshot struct {
	Seq         int64
	Name        string
	Description string
	Ref         string
	Exclude     []string
	MaxBytes    int64
	State       string
	Code        string
	Message     string
	SizeBytes   int64
	ImageID     uint
	StartedAt   *time.Time
	FinishedAt  *time.Time
}

// NewWorkspace is a workspace to create: its rows and, unless Cards is
// none or Stopped, its cards claimed in the same transaction (or a wait
// when WaitDeadline is set and they are busy). HostPorts are allocated by
// the store inside the transaction from PortStart..PortEnd, clear of the
// node's instance, job and workspace ports.
type NewWorkspace struct {
	Workspace
	PortStart, PortEnd int
	// Vendors and MinMemoryBytes limit the cards a rule may pick (empty:
	// any).
	Vendors        []string
	MinMemoryBytes int64
	// MaxPerInstance and MaxCardsPerInstance cap the instance's
	// workspaces and the cards they hold (0: no cap).
	MaxPerInstance      int
	MaxCardsPerInstance int
}

// WorkspaceStart asks a stopped (or failed) workspace to run: Cards to
// claim (none: no card), WaitDeadline to wait for them when busy.
type WorkspaceStart struct {
	ID                  string
	Cards               WorkspaceCards
	WaitDeadline        *time.Time
	Vendors             []string
	MinMemoryBytes      int64
	MaxCardsPerInstance int
}

// WorkspaceRecreate replaces what needs a new container; the writable
// layer is discarded (Generation is bumped).
type WorkspaceRecreate struct {
	ID         string
	Image      string
	Command    []string
	Args       []string
	Env        []WorkspaceEnv
	Mounts     []WorkspaceMount
	Ports      []WorkspacePort
	ShmBytes   int64
	User       string
	WorkingDir string
	PortStart  int
	PortEnd    int
}

// WorkspaceReport is one workspace's observed state from the node that
// sent it: what the store keeps of a proto.AppWorkspaceStatus.
type WorkspaceReport struct {
	NodeID     uint
	ID         string
	State      string
	Generation int64
	Binding    int64
	Start      int64
	Container  bool // the node saw this generation's container
	Code       string
	Message    string
	Removed    bool
	Snapshot   *WorkspaceSnapshotReport
}

// WorkspaceSnapshotReport is a snapshot's outcome as the node reported it.
type WorkspaceSnapshotReport struct {
	Seq       int64
	State     string
	ImageID   string
	SizeBytes int64
	Code      string
	Message   string
}

// WorkspaceSample is a running workspace's latest CPU and memory sample as
// its node reported it (kept in memory by the hub), and when it arrived.
type WorkspaceSample struct {
	CPUPercent  *float64
	MemoryBytes *int64
	At          time.Time
}

// GPUSample is a card's latest telemetry sample (nil fields: none).
type GPUSample struct {
	UtilizationPercent *float64
	MemoryUsedBytes    *int64
	At                 *time.Time
}

// StorageMountGrant is one storage path an administrator allowed an app's
// workspaces to mount: PathPrefix of storage StorageID (relative to its
// root, "" for all of it), read-only unless ReadOnly is false.
type StorageMountGrant struct {
	StorageID  uint
	PathPrefix string
	ReadOnly   bool
}

// Caps on workspaces (settings may lower or raise the per-instance ones).
const (
	DefaultMaxWorkspacesPerInstance     = 16
	DefaultMaxWorkspaceCardsPerInstance = 16
	MaxWorkspacePorts                   = 16
	MaxWorkspaceMounts                  = 32
	MaxWorkspaceEnv                     = 128
	MaxWorkspaceLabels                  = 32
	MaxWorkspaceArgs                    = 256
	MaxSnapshotExcludes                 = 32
	// DefaultSnapshotMaxBytes caps a snapshot image (50 GiB).
	DefaultSnapshotMaxBytes = 50 << 30
)

// Errors of the workspace store methods; errors.Is tells them apart.
var (
	// ErrWorkspaceNameTaken: the instance has a workspace of that name.
	ErrWorkspaceNameTaken = errors.New("the instance has a workspace of that name")
	// ErrWorkspaceState: the workspace is not in a state the operation
	// takes (start of a running one, recreate while it runs, ...).
	ErrWorkspaceState = errors.New("the workspace is not in a state that allows this")
	// ErrWorkspaceLimit: the instance's cap on workspaces is reached.
	ErrWorkspaceLimit = errors.New("the instance has as many workspaces as it may")
	// ErrWorkspaceCardLimit: the instance's workspaces would hold more
	// cards than it may.
	ErrWorkspaceCardLimit = errors.New("the instance's workspaces would hold too many cards")
	// ErrWorkspacePortsExhausted: the node has no free host port for a
	// published port.
	ErrWorkspacePortsExhausted = errors.New("no free host port on the node")
	// ErrNodeHasWorkspaces: a node with workspaces was to be deleted.
	ErrNodeHasWorkspaces = errors.New("the node has workspaces")
	// ErrImageUsedByWorkspace: an image a workspace uses (stopped ones
	// too) was to be deleted.
	ErrImageUsedByWorkspace = errors.New("a workspace uses the image")
)
