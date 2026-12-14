package store

import "time"

// Workspaces (approw.Workspace, ADR 0153): long-lived containers an app
// instance creates through the platform API. A workspace is one row of
// app_workspaces; its command, arguments and snapshot exclusions, its
// environment, labels, mounts and ports are rows of their own; its cards
// are rows of app_job_run_cards with holder 'workspace' (the claim table
// job runs use), keyed by the workspace's ID.

// AppWorkspace is one workspace.
//
// Ownership: platform.
type AppWorkspace struct {
	ID string `gorm:"primaryKey;size:24;index:idx_app_workspaces_node,priority:2"` // "ws-" + 12 hex
	// InstanceID and Name: a name is unique within its instance, and the
	// index lists an instance's workspaces.
	InstanceID  string `gorm:"size:16;not null;uniqueIndex:idx_app_workspaces_instance_name,priority:1"`
	App         string `gorm:"size:40;not null"`
	Name        string `gorm:"size:63;not null;uniqueIndex:idx_app_workspaces_instance_name,priority:2"`
	Description string `gorm:"size:512;not null;default:''"`
	// NodeID with ID: a node's workspaces (its desired state) by index.
	NodeID uint `gorm:"not null;index:idx_app_workspaces_node,priority:1"`
	// Desired is proto.WorkspaceDesired*; State proto.Workspace*; Code and
	// Message a failure's (or a stop reason's) code and English detail.
	Desired string `gorm:"size:16;not null"`
	State   string `gorm:"size:16;not null"`
	Code    string `gorm:"size:64;not null;default:''"`
	Message string `gorm:"size:512;not null;default:''"`
	// Generation names the container, Binding its cards; Created says the
	// node reported this generation's container.
	Generation int64 `gorm:"not null;default:1"`
	Binding    int64 `gorm:"not null;default:1"`
	Created    bool  `gorm:"not null;default:false"`
	// StartSeq counts the starts asked for: it changes the node's body on
	// every start (proto.AppWorkspace.Start), and a report of an earlier
	// start is told apart by it.
	StartSeq int64 `gorm:"not null;default:0"`
	// Image with the index: the image catalog's "used by" counts.
	Image      string `gorm:"size:512;not null;index:idx_app_workspaces_image"`
	ShmBytes   int64  `gorm:"not null;default:0"`
	User       string `gorm:"column:run_as_user;size:64;not null;default:''"`
	WorkingDir string `gorm:"size:512;not null;default:''"`
	// SSHUser is the user the ssh command logs in as (migration 333;
	// workspaces created before it log in as root).
	SSHUser string `gorm:"column:ssh_user;size:32;not null;default:'root'"`
	// GPURule and GPURuleCount are how a start picks cards by rule
	// (approw.CardRule*; "" when it names them, as rows of
	// app_job_run_cards that are not held, or asks for none).
	GPURule      string `gorm:"column:gpu_rule;size:16;not null;default:''"`
	GPURuleCount int    `gorm:"column:gpu_rule_count;not null;default:0"`
	// WaitDeadline and WaitSince are set while it waits for cards (state
	// waiting); the partial index idx_app_workspaces_waiting lists the
	// waiting ones by WaitSince.
	WaitDeadline       *time.Time
	WaitSince          *time.Time
	MaxLifetimeSeconds int    `gorm:"not null;default:0"`
	CreatedVia         string `gorm:"size:16;not null;default:'app'"`
	CreatedBy          uint   `gorm:"not null;default:0"`
	CreatedAt          time.Time
	UpdatedAt          time.Time
	StartedAt          *time.Time
	StoppedAt          *time.Time
	LastTerminalAt     *time.Time
	LastTunnelAt       *time.Time
	LastHTTPAt         *time.Time `gorm:"column:last_http_at"`
	// The last snapshot (SnapshotSeq 0: none asked for).
	SnapshotSeq         int64  `gorm:"not null;default:0"`
	SnapshotName        string `gorm:"size:128;not null;default:''"`
	SnapshotDescription string `gorm:"size:512;not null;default:''"`
	SnapshotRef         string `gorm:"size:512;not null;default:''"`
	SnapshotMaxBytes    int64  `gorm:"not null;default:0"`
	SnapshotState       string `gorm:"size:16;not null;default:''"`
	SnapshotCode        string `gorm:"size:64;not null;default:''"`
	SnapshotMessage     string `gorm:"size:512;not null;default:''"`
	SnapshotSizeBytes   int64  `gorm:"not null;default:0"`
	SnapshotImageID     uint   `gorm:"not null;default:0"`
	SnapshotStartedAt   *time.Time
	SnapshotFinishedAt  *time.Time
}

// AppWorkspaceArg is one element of a workspace's command, arguments or
// snapshot exclusions (List workspaceArg*), in order (Pos).
//
// Ownership: platform.
type AppWorkspaceArg struct {
	WorkspaceID string `gorm:"primaryKey;size:24"`
	List        string `gorm:"primaryKey;size:16"`
	Pos         int    `gorm:"primaryKey;autoIncrement:false"`
	Value       string `gorm:"size:1024;not null;default:''"`
}

// Lists of app_workspace_args.
const (
	workspaceArgCommand = "command"
	workspaceArgArgs    = "args"
	workspaceArgExclude = "snapshot_exclude"
)

// AppWorkspaceEnv is one environment variable a workspace's request set.
//
// Ownership: platform.
type AppWorkspaceEnv struct {
	WorkspaceID string `gorm:"primaryKey;size:24"`
	Name        string `gorm:"primaryKey;size:128"`
	Value       string `gorm:"size:4096;not null;default:''"`
}

// AppWorkspaceLabel is one label of a workspace.
//
// Ownership: platform.
type AppWorkspaceLabel struct {
	WorkspaceID string `gorm:"primaryKey;size:24"`
	Key         string `gorm:"primaryKey;size:63"`
	Value       string `gorm:"size:255;not null;default:''"`
}

// AppWorkspaceMount is one mount of a workspace (approw.WorkspaceMount),
// in order (Pos).
//
// Ownership: platform.
type AppWorkspaceMount struct {
	WorkspaceID string `gorm:"primaryKey;size:24"`
	Pos         int    `gorm:"primaryKey;autoIncrement:false"`
	Kind        string `gorm:"size:16;not null"`
	SourcePath  string `gorm:"size:512;not null;default:''"`
	StorageID   uint   `gorm:"not null;default:0"`
	ModelID     uint   `gorm:"not null;default:0"`
	Target      string `gorm:"size:512;not null"`
	ReadOnly    bool   `gorm:"not null;default:false"`
}

// AppWorkspacePort is one declared port of a workspace: HostPort on its
// node (NodeID, the workspace's) is held while the workspace exists (the
// partial unique index idx_app_workspace_ports_host gives a port of a node
// to one workspace port), EntryPort is the entry port of the pool serving
// it while it is open (idx_app_workspace_ports_entry).
//
// Ownership: platform.
type AppWorkspacePort struct {
	WorkspaceID string `gorm:"primaryKey;size:24"`
	Name        string `gorm:"primaryKey;size:63"`
	// Pos is the port's place in the request: the workspace lists its
	// ports in that order.
	Pos       int    `gorm:"not null;default:0"`
	Port      int    `gorm:"not null"`
	Protocol  string `gorm:"size:8;not null"`
	NodeID    uint   `gorm:"not null"`
	HostPort  int    `gorm:"not null;default:0"`
	EntryPort int    `gorm:"not null;default:0"`
}

// AppStorageMountGrant is one storage path an administrator allowed an
// app's workspaces to mount (approw.StorageMountGrant).
//
// Ownership: platform.
type AppStorageMountGrant struct {
	App        string `gorm:"primaryKey;size:40"`
	StorageID  uint   `gorm:"primaryKey;autoIncrement:false"`
	PathPrefix string `gorm:"primaryKey;size:512"`
	ReadOnly   bool   `gorm:"not null;default:false"`
}
