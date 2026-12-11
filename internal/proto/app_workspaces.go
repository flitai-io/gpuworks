package proto

import (
	"regexp"
	"strconv"
)

// Workspaces (docs/reference/app-platform-api.md "Workspaces", ADR 0153):
// long-lived containers an app instance creates through the platform API,
// each on one node (its filesystem is local to it), holding whole cards
// while it runs. A workspace's container is created once and then only
// started and stopped: its writable layer is the user's files and survives
// a stop. The server hands each node every workspace placed on it, complete
// (AppWorkspace); the agent runs them in its apps manager, apart from the
// resident services (which are recreated on each generation) and the job
// runs (which run once).

// CapAppWorkspaces: the agent runs AppWorkspace and reports
// AppWorkspaceStatus. The server places a workspace only on a node that
// advertises it. Advertised only when the node's runtime can start a
// stopped container again (runtime.ContainerStarter) and publish ports
// (runtime.PortPublisher).
const CapAppWorkspaces = "apps.workspaces"

// CapAppWorkspaceSnapshots: the agent can commit a workspace's container to
// an image (runtime.Committer). Snapshots of workspaces on other nodes are
// refused with ErrorWorkspaceSnapshotUnsupported.
const CapAppWorkspaceSnapshots = "apps.workspaces.snapshots"

// TStatusAppWorkspace carries one AppWorkspaceStatus (agent -> server).
const TStatusAppWorkspace = "status.app_workspace"

// AppWorkspaceContainerPrefix names every workspace container:
// AppWorkspaceContainerPrefix + ID. It is neither the instance prefix
// ("gpuworks-"), AppContainerPrefix nor AppJobContainerPrefix, so no other
// sweep takes a workspace's container for one of its own. The apps orphan
// sweep never removes a workspace container (its writable layer is the
// user's files): a workspace container no desired state names is reported
// and left alone.
const AppWorkspaceContainerPrefix = "gwws-"

// workspaceIDPattern is a workspace ID: "ws-" + 12 lowercase hex.
var workspaceIDPattern = regexp.MustCompile(`^ws-[0-9a-f]{12}$`)

// ValidAppWorkspaceID reports whether id is a well-formed workspace ID.
// Anything else is refused where an ID names a container, a file or a log
// stream; it never matches an app instance ID, a job run ID or an instance
// UUID.
func ValidAppWorkspaceID(id string) bool { return workspaceIDPattern.MatchString(id) }

// Desired states of a workspace (AppWorkspace.Desired).
const (
	WorkspaceDesiredRunning = "running"
	WorkspaceDesiredStopped = "stopped"
	// WorkspaceDesiredDeleted: remove the container (and the images the
	// agent made for its card bindings); report Removed once it is gone.
	WorkspaceDesiredDeleted = "deleted"
)

// Workspace states (AppWorkspaceStatus.State, and the ones the server
// sets: WorkspaceWaiting before the cards are claimed, WorkspaceDeleting
// while the node removes it).
const (
	WorkspaceWaiting      = "waiting"
	WorkspacePending      = "pending"
	WorkspacePulling      = "pulling"
	WorkspaceStarting     = "starting"
	WorkspaceRunning      = "running"
	WorkspaceStopping     = "stopping"
	WorkspaceStopped      = "stopped"
	WorkspaceFailed       = "failed"
	WorkspaceSnapshotting = "snapshotting"
	WorkspaceDeleting     = "deleting"
)

// AppWorkspace is one workspace a node holds, complete.
//
// Generation names the container: the agent creates the container of a
// generation once (an existing one of that generation is adopted, never
// recreated) and a body of a higher generation is a recreate: the old
// container and its writable layer go and a new one is created. Binding
// names the cards (and the published ports' environment) the container was
// created with: a body whose Binding differs from the container's while
// the container is stopped is a rebind: the agent commits the stopped
// container's writable layer to a node-local image
// (WorkspaceBindingImage), creates the container again from that image
// with the new cards, and removes the old one, so the files survive and
// the devices change. A container is never created for a workspace whose
// container went missing after it was created (ErrorWorkspaceContainerLost).
type AppWorkspace struct {
	// ID is the workspace's ID (ValidAppWorkspaceID); it names the
	// container (AppWorkspaceContainerPrefix).
	ID string `json:"id"`
	// Instance is the app instance the workspace belongs to, App its app,
	// Name the workspace's name within the instance: labels and logs only.
	Instance string `json:"instance"`
	App      string `json:"app"`
	Name     string `json:"name"`
	// Desired is WorkspaceDesired*.
	Desired    string `json:"desired"`
	Generation int64  `json:"generation"`
	Binding    int64  `json:"binding"`
	// Created: the server has seen this generation's container exist. An
	// agent that finds no container for a created generation reports
	// ErrorWorkspaceContainerLost and never creates one.
	Created bool `json:"created,omitempty"`
	// Start counts the starts the server asked for (0: an older server). A
	// body whose Start differs from the one the agent last held is a new
	// start even when nothing else changed (a stop and a start the bus
	// merged into one body): the agent lets go of a failure it held to and,
	// when the container still runs, restarts it. The agent reports the
	// Start it acted on, so the server can tell a report of an earlier start.
	Start int64 `json:"start,omitempty"`

	Image               string               `json:"image"`
	ImagePullCandidates []ImagePullCandidate `json:"image_pull_candidates,omitempty"`
	// Entrypoint overrides the image's entrypoint (the request's command);
	// Command are the arguments (the request's args). Empty keeps the
	// image's.
	Entrypoint []string          `json:"entrypoint,omitempty"`
	Command    []string          `json:"command,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	// Mounts are directories of storages (the instance's data, granted
	// storage paths); ModelMounts platform models, read-only.
	Mounts      []AppMount         `json:"mounts,omitempty"`
	ModelMounts []AppJobModelMount `json:"model_mounts,omitempty"`
	// GPUIndexes are the cards the workspace holds while it runs, granted
	// through the node's device injection; GPUIdents their hardware
	// identities in the same order, when known. Empty: no card.
	GPUIndexes []int    `json:"gpu_indexes,omitempty"`
	GPUIdents  []string `json:"gpu_idents,omitempty"`
	// Ports are published on the node's loopback (127.0.0.1:HostPort ->
	// the container's Port); the container runs on the runtime's bridge
	// network, never the host's.
	Ports    []AppWorkspacePort `json:"ports,omitempty"`
	ShmBytes int64              `json:"shm_bytes,omitempty"`
	// User is "uid" or "uid:gid" (empty: the image's); WorkingDir the
	// container's working directory (empty: the image's).
	User       string `json:"user,omitempty"`
	WorkingDir string `json:"working_dir,omitempty"`

	// Snapshot asks for the container to be committed to an image; nil
	// for none. The agent commits once per Snapshot.Seq and reports the
	// outcome with that Seq; a body still carrying a Seq the agent already
	// reported is not committed again.
	Snapshot *AppWorkspaceSnapshot `json:"snapshot,omitempty"`
}

// AppWorkspacePort is one published port of a workspace.
type AppWorkspacePort struct {
	Name     string `json:"name"`
	Port     int    `json:"port"`
	HostPort int    `json:"host_port"`
}

// AppWorkspaceSnapshot is one snapshot the server asks for.
type AppWorkspaceSnapshot struct {
	Seq int64 `json:"seq"`
	// Ref is the image reference to commit to (WorkspaceSnapshotRef).
	Ref string `json:"ref"`
	// MaxBytes caps the resulting image's size: the agent refuses before
	// committing when the container's writable layer plus its image
	// already exceed it, and removes the image after committing when it
	// is larger (ErrorWorkspaceSnapshotTooLarge).
	MaxBytes int64 `json:"max_bytes"`
	// Exclude are absolute container paths left out of the image besides
	// the mounts (which a commit never captures). Honoured only for a
	// stopped container whose runtime exposes its writable layer's
	// directory (runtime.WritableLayerDirer): the agent moves the paths
	// aside inside that directory, commits, and moves them back; otherwise
	// ErrorWorkspaceSnapshotExcludeUnsupported.
	Exclude []string `json:"exclude,omitempty"`
}

// WorkspaceSnapshotRepository is the local repository every snapshot image
// is committed to: WorkspaceSnapshotRepository + ":" + <workspace ID> +
// "-" + <seq>, never pushed anywhere (WorkspaceSnapshotRef).
const WorkspaceSnapshotRepository = "gpuworks.local/workspace-snapshot"

// WorkspaceBindingRepository holds the images a rebind commits a stopped
// container's writable layer to: WorkspaceBindingRepository + ":" +
// <workspace ID> + "-b" + <binding>. The agent removes the previous one
// when it rebinds again and every one of a workspace when it is deleted.
const WorkspaceBindingRepository = "gpuworks.local/workspace-binding"

// AppWorkspaceStatus is one workspace's observed state.
type AppWorkspaceStatus struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Generation and Binding are the container's (0 while none exists).
	Generation int64 `json:"generation,omitempty"`
	Binding    int64 `json:"binding,omitempty"`
	// Start is the body's Start the agent acted on (AppWorkspace.Start).
	Start int64 `json:"start,omitempty"`
	// Container: the agent saw the container of Generation on the node
	// when it reported (the server then knows the generation was created:
	// AppWorkspace.Created). A stopped workspace whose container was never
	// made, or was just discarded by a recreate, reports without it.
	Container bool `json:"container,omitempty"`
	// Code is a stable failure code when State is failed
	// (ErrorWorkspace*, ErrorAppImagePull, ErrorAppMount,
	// ErrorAppRuntimeUnsupported); Message the English detail, a fallback.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	// Pull progress while State is pulling.
	Progress   float64 `json:"progress,omitempty"`
	BytesDone  int64   `json:"bytes_done,omitempty"`
	BytesTotal int64   `json:"bytes_total,omitempty"`
	// Removed: the container is gone after Desired deleted.
	Removed bool `json:"removed,omitempty"`
	// Snapshot is the outcome of the last snapshot the agent took (or is
	// taking), nil for none.
	Snapshot *AppWorkspaceSnapshotStatus `json:"snapshot,omitempty"`
	// CPU and memory of the running container, when the runtime reports
	// them (nil otherwise).
	CPUPercent  *float64 `json:"cpu_percent,omitempty"`
	MemoryBytes *int64   `json:"memory_bytes,omitempty"`
}

// Snapshot outcomes (AppWorkspaceSnapshotStatus.State).
const (
	WorkspaceSnapshotRunning   = "running"
	WorkspaceSnapshotSucceeded = "succeeded"
	WorkspaceSnapshotFailed    = "failed"
)

// AppWorkspaceSnapshotStatus is a snapshot's outcome on the node.
type AppWorkspaceSnapshotStatus struct {
	Seq   int64  `json:"seq"`
	State string `json:"state"`
	Ref   string `json:"ref,omitempty"`
	// ImageID is the committed image's ID, SizeBytes its size.
	ImageID   string `json:"image_id,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
}

// Workspace failure codes (AppWorkspaceStatus.Code, the snapshot's Code,
// and the ones the server sets).
const (
	// ErrorWorkspaceContainerLost: the container of a workspace that was
	// created is gone; the platform never creates it again (the user's
	// files were in it). Delete the workspace, or recreate it.
	ErrorWorkspaceContainerLost = "WORKSPACE_CONTAINER_LOST"
	// ErrorWorkspaceStart: the container could not be created or started.
	ErrorWorkspaceStart = "WORKSPACE_START_FAILED"
	// ErrorWorkspaceDevices: the cards could not be granted.
	ErrorWorkspaceDevices = "WORKSPACE_DEVICES_FAILED"
	// ErrorWorkspaceExited: the container exited by itself while it was
	// to run (the message names its exit code); its files are kept, start
	// it again.
	ErrorWorkspaceExited = "WORKSPACE_EXITED"
	// ErrorWorkspaceRebind: committing the stopped container to change its
	// cards failed; the container is kept as it was.
	ErrorWorkspaceRebind = "WORKSPACE_REBIND_FAILED"
	// ErrorWorkspacePortsUnsupported: the node's runtime cannot publish a
	// container's ports.
	ErrorWorkspacePortsUnsupported = "WORKSPACE_PORTS_UNSUPPORTED"
	// ErrorWorkspaceSnapshotUnsupported: the node's runtime cannot commit
	// a container to an image.
	ErrorWorkspaceSnapshotUnsupported = "WORKSPACE_SNAPSHOT_UNSUPPORTED"
	// ErrorWorkspaceSnapshotTooLarge: the snapshot would exceed (or
	// exceeded) {max_bytes}; {size_bytes} is the size found.
	ErrorWorkspaceSnapshotTooLarge = "WORKSPACE_SNAPSHOT_TOO_LARGE"
	// ErrorWorkspaceSnapshotExcludeUnsupported: exclude paths were given
	// but cannot be honoured (the message names why: the workspace runs - stop
	// it first; runtime, the node's runtime does not expose the writable
	// layer).
	ErrorWorkspaceSnapshotExcludeUnsupported = "WORKSPACE_SNAPSHOT_EXCLUDE_UNSUPPORTED"
	// ErrorWorkspaceSnapshotFailed: the commit failed.
	ErrorWorkspaceSnapshotFailed = "WORKSPACE_SNAPSHOT_FAILED"
	// ErrorWorkspaceModelUnavailable: a platform model the workspace
	// mounts is not readable on its node (not there, not ready, or its
	// directory gone): the start fails instead of binding a missing path.
	ErrorWorkspaceModelUnavailable = "WORKSPACE_MODEL_UNAVAILABLE"
	// ErrorWorkspaceNodeLost: the node was deleted with the workspace on
	// it (a forced node delete).
	ErrorWorkspaceNodeLost = "WORKSPACE_NODE_LOST"
	// ErrorWorkspaceWaitTimeout: a start waited {seconds} for its cards
	// and they did not come free; the workspace is stopped again (a stop
	// reason).
	ErrorWorkspaceWaitTimeout = "WORKSPACE_WAIT_TIMEOUT"
	// ErrorWorkspaceLifetime: the workspace ran past its
	// max_lifetime_seconds and the platform stopped it (a stop reason,
	// not a failure: the state is stopped).
	ErrorWorkspaceLifetime = "WORKSPACE_LIFETIME_EXCEEDED"
)

// Workspace environment variables the platform sets in the container,
// besides GPUWORKS_PORT_<NAME> per published port (WorkspacePortEnv).
const (
	EnvWorkspaceID         = "GPUWORKS_WORKSPACE_ID"
	EnvWorkspaceName       = "GPUWORKS_WORKSPACE_NAME"
	EnvWorkspaceGPUIndexes = "GPUWORKS_GPU_INDEXES"
)

// WorkspacePortEnv is the variable that carries a published port's host
// port: "GPUWORKS_PORT_" + the port's name upper-cased, "-" written "_"
// (port names are lower-case slugs).
func WorkspacePortEnv(name string) string {
	out := []byte("GPUWORKS_PORT_")
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z':
			c -= 'a' - 'A'
		case c == '-':
			c = '_'
		}
		out = append(out, c)
	}
	return string(out)
}

// WorkspaceSnapshotRef is the image reference snapshot seq of workspace id
// is committed to.
func WorkspaceSnapshotRef(id string, seq int64) string {
	return WorkspaceSnapshotRepository + ":" + id + "-" + strconv.FormatInt(seq, 10)
}

// WorkspaceBindingImage is the image a rebind of workspace id to binding
// commits the stopped container to.
func WorkspaceBindingImage(id string, binding int64) string {
	return WorkspaceBindingRepository + ":" + id + "-b" + strconv.FormatInt(binding, 10)
}
