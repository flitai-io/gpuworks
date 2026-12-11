package dto

import "time"

// Workspaces (docs/reference/app-platform-api.md "Workspaces", ADR 0153):
// long-lived containers an app instance creates through the platform API
// ($GPUWORKS_PLATFORM_URL/v1/workspaces), one node each, holding whole
// cards while they run. The console's administrators see and act on them
// below /api/v1/app-workspaces with the same DTOs.

// AppWorkspaceCreateRequest creates a workspace for the calling instance.
//
// Name is a slug (lower-case letters, digits and '-', 1-63, starting with
// a letter or digit), unique within the instance. Image is any image
// reference; the node pulls it under the site's pull source rules and
// registry logins. Command replaces the image's entrypoint and Args are
// its arguments (each omitted: the image's). NodeUUID is the node to run
// on (omitted: the instance's own node). GPUs asks for whole cards when it
// starts (omitted: none). Wait lets a start whose cards are busy wait for
// them (the job runs' wait rule). ShmSize is /dev/shm's size in compose
// form ("8g", "512m"; omitted: the runtime's default). Ports are published
// on the node's loopback; MaxLifetimeSeconds stops it once it has run that
// long since its last start (0: never). SSHUser is the user the
// ready-to-copy ssh command logs in as (Connect.SSHCommand; omitted:
// root); the image's SSH server decides whether that user exists.
type AppWorkspaceCreateRequest struct {
	Name               string                    `json:"name"`
	Description        string                    `json:"description,omitempty"`
	Image              string                    `json:"image"`
	Command            []string                  `json:"command,omitempty"`
	Args               []string                  `json:"args,omitempty"`
	Env                map[string]string         `json:"env,omitempty"`
	NodeUUID           string                    `json:"node_uuid,omitempty"`
	GPUs               *AppWorkspaceGPUs         `json:"gpus,omitempty"`
	Wait               *AppJobRunWait            `json:"wait,omitempty"`
	ShmSize            string                    `json:"shm_size,omitempty"`
	Mounts             []AppWorkspaceMount       `json:"mounts,omitempty"`
	Ports              []AppWorkspacePortRequest `json:"ports,omitempty"`
	User               string                    `json:"user,omitempty"`
	WorkingDir         string                    `json:"working_dir,omitempty"`
	Labels             map[string]string         `json:"labels,omitempty"`
	MaxLifetimeSeconds int                       `json:"max_lifetime_seconds,omitempty"`
	SSHUser            string                    `json:"ssh_user,omitempty"`
}

// AppWorkspaceGPUs asks for whole cards: Indexes names them, or Rule picks
// them from the idle cards ("count" with Count; "all_idle": every idle
// card, at least one). Neither: no card.
type AppWorkspaceGPUs struct {
	Indexes []int  `json:"indexes,omitempty"`
	Rule    string `json:"rule,omitempty"`
	Count   int    `json:"count,omitempty"`
}

// AppWorkspaceMount is one mount. Kind "data" binds SourcePath of the
// calling instance's data directory; "storage" binds SourcePath (relative
// to the storage's root) of storage StorageID, within a storage mount the
// administrator granted the app; "model" binds platform model ModelID
// read-only. Target is an absolute container path.
type AppWorkspaceMount struct {
	Kind       string `json:"kind"`
	SourcePath string `json:"source_path,omitempty"`
	StorageID  uint   `json:"storage_id,omitempty"`
	ModelID    uint   `json:"model_id,omitempty"`
	Target     string `json:"target"`
	ReadOnly   bool   `json:"read_only"`
}

// AppWorkspacePortRequest declares one container port: Name a slug
// unique within the workspace, Port 1-65535, Protocol "http" (served
// through an entry port, WebSocket included) or "tcp" (through the
// platform's tunnel: SSH and the like).
type AppWorkspacePortRequest struct {
	Name     string `json:"name"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

// AppWorkspaceStartRequest starts a stopped or failed workspace. GPUs
// omitted asks for the cards it asked for last (preferring the very cards
// it held last); WithoutGPUs starts it with no card whatever it asked for
// before. Wait lets it wait for busy cards.
type AppWorkspaceStartRequest struct {
	GPUs        *AppWorkspaceGPUs `json:"gpus,omitempty"`
	Wait        *AppJobRunWait    `json:"wait,omitempty"`
	WithoutGPUs bool              `json:"without_gpus,omitempty"`
}

// AppWorkspacePatchRequest changes what needs no new container: the
// description, and the labels (replaced whole when given).
type AppWorkspacePatchRequest struct {
	Description *string           `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// AppWorkspaceRecreateRequest replaces what needs a new container. The
// container and its writable layer - every file written outside the
// mounts - are discarded, which DiscardChanges must say (true) or the
// request is refused (WORKSPACE_DISCARD_REQUIRED). A field omitted keeps
// its value; a field given replaces it whole. The workspace must be
// stopped or failed; it stays stopped.
type AppWorkspaceRecreateRequest struct {
	DiscardChanges bool                      `json:"discard_changes"`
	Image          *string                   `json:"image,omitempty"`
	Command        []string                  `json:"command,omitempty"`
	Args           []string                  `json:"args,omitempty"`
	Env            map[string]string         `json:"env,omitempty"`
	Mounts         []AppWorkspaceMount       `json:"mounts,omitempty"`
	Ports          []AppWorkspacePortRequest `json:"ports,omitempty"`
	ShmSize        *string                   `json:"shm_size,omitempty"`
	User           *string                   `json:"user,omitempty"`
	WorkingDir     *string                   `json:"working_dir,omitempty"`
}

// AppWorkspaceSnapshotRequest commits the workspace's container to an
// image on its node. Exclude are absolute paths left out besides the
// mounts (honoured for a stopped workspace on a runtime that exposes its
// writable layer).
type AppWorkspaceSnapshotRequest struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Exclude     []string `json:"exclude,omitempty"`
}

// AppWorkspace is one workspace.
//
// State is what it is doing (waiting, pending, pulling, starting,
// running, stopping, stopped, failed, snapshotting, deleting); Desired what
// it was asked to be (running, stopped, deleted). Failure is set when
// State is failed, and when a stop had a reason (the platform stopped it
// at its lifetime: WORKSPACE_LIFETIME_EXCEEDED). Node.Online false means
// the node is unreachable: State is the last one known.
//
// GPUIndexes are the cards it holds now ([] while stopped); LastGPUIndexes
// the cards it held last. Wait is set while it waits for cards. Actions
// are what the caller may do now, computed by the server: stop, start,
// restart, delete, recreate, snapshot, open_port, terminal.
type AppWorkspace struct {
	ID                 string                `json:"id"`
	InstanceID         string                `json:"instance_id"`
	InstanceName       string                `json:"instance_name"`
	App                string                `json:"app"`
	Name               string                `json:"name"`
	Description        string                `json:"description"`
	State              string                `json:"state"`
	Desired            string                `json:"desired"`
	Failure            *AppJobRunFailure     `json:"failure"`
	Node               AppWorkspaceNode      `json:"node"`
	Image              string                `json:"image"`
	Command            []string              `json:"command"`
	Args               []string              `json:"args"`
	Env                map[string]string     `json:"env"`
	Labels             map[string]string     `json:"labels"`
	Mounts             []AppWorkspaceMount   `json:"mounts"`
	Ports              []AppWorkspacePort    `json:"ports"`
	GPUs               AppWorkspaceGPUs      `json:"gpus"`
	GPUIndexes         []int                 `json:"gpu_indexes"`
	LastGPUIndexes     []int                 `json:"last_gpu_indexes"`
	ShmBytes           int64                 `json:"shm_bytes"`
	User               string                `json:"user"`
	WorkingDir         string                `json:"working_dir"`
	SSHUser            string                `json:"ssh_user"`
	Wait               *AppWorkspaceWait     `json:"wait"`
	MaxLifetimeSeconds int                   `json:"max_lifetime_seconds"`
	StopsAt            *time.Time            `json:"stops_at"`
	CreatedVia         string                `json:"created_via"`
	CreatedBy          *AppWorkspaceUser     `json:"created_by"`
	CreatedAt          time.Time             `json:"created_at"`
	UpdatedAt          time.Time             `json:"updated_at"`
	StartedAt          *time.Time            `json:"started_at"`
	StoppedAt          *time.Time            `json:"stopped_at"`
	Activity           AppWorkspaceActivity  `json:"activity"`
	Snapshot           *AppWorkspaceSnapshot `json:"snapshot"`
	Connect            AppWorkspaceConnect   `json:"connect"`
	Actions            []string              `json:"actions"`
}

// AppWorkspaceNode is the node a workspace is pinned to.
type AppWorkspaceNode struct {
	UUID   string `json:"uuid"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

// AppWorkspaceUser is the account a workspace was created for (the
// signed-in administrator, or the user an app forwarded the identity of).
type AppWorkspaceUser struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
}

// AppWorkspacePort is one published port: HostPort is the node-loopback
// port the platform allocated (also in $GPUWORKS_PORT_<NAME>); EntryPort
// the entry port serving an http port while it is open (0: not open).
type AppWorkspacePort struct {
	Name      string `json:"name"`
	Port      int    `json:"port"`
	Protocol  string `json:"protocol"`
	HostPort  int    `json:"host_port"`
	EntryPort int    `json:"entry_port"`
}

// AppWorkspaceWait is a start waiting for cards: since when, until when,
// and why it cannot start now (the claim's reason, read now).
type AppWorkspaceWait struct {
	Since    time.Time         `json:"since"`
	Deadline time.Time         `json:"deadline"`
	Reason   *AppJobRunFailure `json:"reason"`
}

// AppWorkspaceActivity is the last use through the platform of each way
// in (nil: never), at most a minute stale: what an idle policy reads.
type AppWorkspaceActivity struct {
	LastTerminalAt *time.Time `json:"last_terminal_at"`
	LastTunnelAt   *time.Time `json:"last_tunnel_at"`
	LastHTTPAt     *time.Time `json:"last_http_at"`
}

// AppWorkspaceSnapshot is a workspace's last snapshot: State running,
// succeeded or failed; Ref the local image reference; ImageID the image
// catalog row once it succeeded; Failure its code when it failed.
type AppWorkspaceSnapshot struct {
	Seq         int64             `json:"seq"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Ref         string            `json:"ref"`
	Exclude     []string          `json:"exclude"`
	State       string            `json:"state"`
	Failure     *AppJobRunFailure `json:"failure"`
	MaxBytes    int64             `json:"max_bytes"`
	SizeBytes   int64             `json:"size_bytes"`
	ImageID     uint              `json:"image_id"`
	StartedAt   *time.Time        `json:"started_at"`
	FinishedAt  *time.Time        `json:"finished_at"`
}

// AppWorkspaceConnect holds ready-to-copy command lines, computed by the
// server from its external URL: SSHCommand for a tcp port named "ssh" (or
// the only tcp port when there is one), ForwardCommands one per tcp port.
// The commands never carry a token: the CLI reads it from $GPUWORKS_TOKEN.
type AppWorkspaceConnect struct {
	SSHCommand      string                       `json:"ssh_command,omitempty"`
	ForwardCommands []AppWorkspaceForwardCommand `json:"forward_commands"`
}

// AppWorkspaceForwardCommand forwards one tcp port to a local port.
type AppWorkspaceForwardCommand struct {
	Port    string `json:"port"`
	Command string `json:"command"`
}

// AppWorkspacePortOpen is the address that opens an http port: a one-time
// URL on an entry port (valid for 60 seconds) that sets the entry cookie.
type AppWorkspacePortOpen struct {
	URL       string `json:"url"`
	EntryPort int    `json:"entry_port"`
}

// AppWorkspaceStats is what an idle policy reads: the latest telemetry of
// each held card, the container's CPU and memory when the node reports
// them, and the last activity. CPUPercent is the container runtime's
// (docker/nerdctl stats): 100 is one CPU fully busy, so it reaches
// CPUCores x 100; CPUCores is the node's logical CPU count, the bound a
// workspace has (it is not given a CPU limit), nil when unknown.
type AppWorkspaceStats struct {
	ID          string                `json:"id"`
	State       string                `json:"state"`
	GPUs        []AppWorkspaceGPUStat `json:"gpus"`
	CPUPercent  *float64              `json:"cpu_percent"`
	CPUCores    *int                  `json:"cpu_cores"`
	MemoryBytes *int64                `json:"memory_bytes"`
	SampledAt   *time.Time            `json:"sampled_at"`
	Activity    AppWorkspaceActivity  `json:"activity"`
}

// AppWorkspaceGPUStat is one held card's latest sample (nil: none yet).
type AppWorkspaceGPUStat struct {
	Index              int        `json:"index"`
	UtilizationPercent *float64   `json:"utilization_percent"`
	MemoryUsedBytes    *int64     `json:"memory_used_bytes"`
	MemoryTotalBytes   int64      `json:"memory_total_bytes"`
	SampledAt          *time.Time `json:"sampled_at"`
}

// AppStorageMountGrant is one storage path an administrator lets an app's
// workspaces mount: PathPrefix (relative to the storage's root, "" for
// all of it) of storage StorageID, read-only unless ReadOnly is false.
type AppStorageMountGrant struct {
	StorageID  uint   `json:"storage_id"`
	PathPrefix string `json:"path_prefix"`
	ReadOnly   bool   `json:"read_only"`
}

// AppWorkspaceOptions is what an app's form that creates a workspace needs
// (GET ${GPUWORKS_PLATFORM_URL}/v1/workspaces/options): the connected
// nodes, each with whether it can hold a workspace and its cards; the
// platform models a workspace may mount; the storage paths the app was
// granted; and the bounds a workspace is held to.
type AppWorkspaceOptions struct {
	Nodes         []AppWorkspaceNodeOption  `json:"nodes"`
	Models        []AppJobModelRef          `json:"models"`
	StorageMounts []AppWorkspaceStorageOpt  `json:"storage_mounts"`
	Limits        AppWorkspaceOptionsLimits `json:"limits"`
}

// AppWorkspaceNodeOption is one connected node: why it cannot hold a
// workspace ("" when it can; agent: its agent runs none), whether the
// instance's data directory is readable there (a data mount needs it), the
// models of the query (?model=) whose files it cannot read, and every card
// with whether it is idle now.
type AppWorkspaceNodeOption struct {
	NodeUUID          string           `json:"node_uuid"`
	NodeName          string           `json:"node_name"`
	Reason            string           `json:"reason"`
	InstanceData      bool             `json:"instance_data"`
	MissingModels     []uint           `json:"missing_models"`
	AcceleratorVendor string           `json:"accelerator_vendor"`
	GPUs              []AppPlatformGPU `json:"gpus"`
}

// AppWorkspaceStorageOpt is a storage mount grant with its storage's name.
type AppWorkspaceStorageOpt struct {
	StorageID   uint   `json:"storage_id"`
	StorageName string `json:"storage_name"`
	PathPrefix  string `json:"path_prefix"`
	ReadOnly    bool   `json:"read_only"`
}

// AppWorkspaceOptionsLimits are the bounds of an instance's workspaces:
// how many it may have, how many cards they may hold at once, and the
// largest snapshot image.
type AppWorkspaceOptionsLimits struct {
	Workspaces       int   `json:"workspaces"`
	Cards            int   `json:"cards"`
	SnapshotMaxBytes int64 `json:"snapshot_max_bytes"`
}
