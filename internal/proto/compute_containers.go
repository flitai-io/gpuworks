package proto

import (
	"regexp"
	"strconv"
	"strings"
)

// Compute containers ("compute containers" in code, ADR 0173): long-lived containers
// a user creates, each on one node, holding whole cards while it runs. A
// compute container's container is created once and then only started and stopped:
// its writable layer is the user's files and survives a stop. The server
// hands each node every compute container placed on it, complete (ComputeContainer).

// CapComputeContainers: the agent runs ComputeContainer, reports
// ComputeContainerStatus and serves StreamComputeContainerTunnel. Advertised
// only by an agent that runs as root with a runtime that can start a stopped
// container again, commit one and enforce CPU and memory limits. The server
// places compute containers only on such nodes.
const CapComputeContainers = "compute_containers"

// CapPrivilegedComputeContainers: the agent also runs those with
// ComputeContainer.Privileged; an older one would run them without.
const CapPrivilegedComputeContainers = "compute_containers.privileged"

// CapHostNetworkComputeContainers: the agent also runs those with
// ComputeContainer.HostNetwork and knows ComputeContainer.Prepare; an older one
// would start them on the compute containers' own network, each when it can.
const CapHostNetworkComputeContainers = "compute_containers.host_network"

// TStatusComputeContainer carries one ComputeContainerStatus (agent -> server).
const TStatusComputeContainer = "status.compute_container"

// StreamComputeContainerTunnel (server opens, data lane): a byte stream to TCP
// port Port on the loopback inside the container of compute container Ref. The
// agent connects first and answers one line, a ComputeContainerTunnelReply,
// before any byte.
const StreamComputeContainerTunnel = "compute_container.tunnel"

// ComputeContainerTunnelReply says whether the connection was made. Code is
// empty when it was, else ErrorComputeContainerNotRunning or
// ErrorComputeContainerPortRefused.
type ComputeContainerTunnelReply struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// ComputeContainerSSHPort is where the platform's SSH server listens, on the
// loopback inside every compute container. It is not 22, which belongs to an
// sshd the user's image may have.
const ComputeContainerSSHPort = 39022

// ComputeContainerPrefix names every compute container:
// ComputeContainerPrefix + ID. No other sweep's prefix matches it, and the
// agent never removes a compute container no desired state names: its
// writable layer is the user's files.
const ComputeContainerPrefix = "gwcc-"

// computeContainerIDPattern is a compute container ID: "cc-" + 12 lowercase hex.
var computeContainerIDPattern = regexp.MustCompile(`^cc-[0-9a-f]{12}$`)

// ValidComputeContainerID reports whether id is a well-formed compute container ID.
// Anything else is refused where an ID names a container, a file or a log
// stream; it never matches an instance UUID.
func ValidComputeContainerID(id string) bool { return computeContainerIDPattern.MatchString(id) }

// Desired states of a compute container (ComputeContainer.Desired).
const (
	ComputeContainerDesiredRunning = "running"
	ComputeContainerDesiredStopped = "stopped"
	// ComputeContainerDesiredDeleted: remove the container (and the images the
	// agent made for its card bindings); report Removed once it is gone.
	ComputeContainerDesiredDeleted = "deleted"
)

// ComputeContainer states (ComputeContainerStatus.State, and the ones the
// server sets: ComputeContainerMoving while the files come from the compute
// container it replaces, ComputeContainerWaiting before the cards are claimed,
// ComputeContainerDeleting while the node removes it).
const (
	ComputeContainerMoving       = "moving"
	ComputeContainerWaiting      = "waiting"
	ComputeContainerPending      = "pending"
	ComputeContainerPulling      = "pulling"
	ComputeContainerPrepared     = "prepared"
	ComputeContainerStarting     = "starting"
	ComputeContainerRunning      = "running"
	ComputeContainerStopping     = "stopping"
	ComputeContainerStopped      = "stopped"
	ComputeContainerFailed       = "failed"
	ComputeContainerSnapshotting = "snapshotting"
	ComputeContainerDeleting     = "deleting"
)

// ComputeContainerStates are all of them.
func ComputeContainerStates() []string {
	return []string{ComputeContainerMoving, ComputeContainerWaiting, ComputeContainerPending, ComputeContainerPulling, ComputeContainerPrepared, ComputeContainerStarting, ComputeContainerRunning,
		ComputeContainerStopping, ComputeContainerStopped, ComputeContainerFailed, ComputeContainerSnapshotting, ComputeContainerDeleting}
}

// ComputeContainer is one compute container a node holds, complete.
//
// Generation names the container: the agent creates the container of a
// generation once (an existing one of that generation is adopted, never
// recreated) and a body of a higher generation is a recreate: the old
// container and its writable layer go and a new one is created. Binding
// names the cards the container was
// created with: a body whose Binding differs from the container's while
// the container is stopped is a rebind: the agent commits the stopped
// container's writable layer to a node-local image
// (ComputeContainerBindingImage), creates the container again from that image
// with the new cards, and removes the old one, so the files survive and
// the devices change. A container is never created for a compute container whose
// container went missing after it was created (ErrorComputeContainerLost).
type ComputeContainer struct {
	// ID is the compute container's ID (ValidComputeContainerID); it names the
	// container (ComputeContainerPrefix).
	ID string `json:"id"`
	// Name is the compute container's name: the container's hostname and logs only.
	Name string `json:"name"`
	// Desired is ComputeContainerDesired*.
	Desired    string `json:"desired"`
	Generation int64  `json:"generation"`
	Binding    int64  `json:"binding"`
	// Created: the server has seen this generation's container exist. An
	// agent that finds no container for a created generation reports
	// ErrorComputeContainerLost and never creates one.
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
	// RunProgram: run the image's program (its entrypoint and command) beside
	// the platform's SSH server. Without it the container only stays up: many
	// images start a service by themselves, which would take the cards the
	// user came for.
	RunProgram bool `json:"run_program,omitempty"`
	// Privileged: the container runs with every capability and device of the
	// node. The server sends it to agents with CapPrivilegedComputeContainers.
	Privileged bool `json:"privileged,omitempty"`
	// HostNetwork: the container is on the node's own network and not on the
	// compute containers'. The server gives nodes a member
	// only when their agents have CapHostNetworkComputeContainers, and at most
	// one.
	HostNetwork *ComputeContainerHostNetwork `json:"host_network,omitempty"`
	// Prepare: have the image on the node, report ComputeContainerPrepared and
	// go no further until a body without it comes. It says nothing about a
	// container that exists.
	Prepare bool `json:"prepare,omitempty"`
	// Entrypoint and Command override the image's; empty keeps them.
	Entrypoint []string          `json:"entrypoint,omitempty"`
	Command    []string          `json:"command,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	// Mounts are directories of storages: the data volume and shared
	// directories. Models are platform models, always read-only.
	Mounts []ComputeContainerMount      `json:"mounts,omitempty"`
	Models []ComputeContainerModelMount `json:"models,omitempty"`
	// GPUIndexes are the cards the compute container holds while it runs, granted
	// through the node's device injection; GPUIdents their hardware
	// identities in the same order, when known. Empty: no card.
	GPUIndexes []int    `json:"gpu_indexes,omitempty"`
	GPUIdents  []string `json:"gpu_idents,omitempty"`
	// CPUMillis, MemoryBytes and PidsLimit are the container's hard limits;
	// ShmBytes (/dev/shm) counts against MemoryBytes. A compute container always has
	// them: a body without one is refused.
	CPUMillis   int64 `json:"cpu_millis"`
	MemoryBytes int64 `json:"memory_bytes"`
	PidsLimit   int64 `json:"pids_limit"`
	ShmBytes    int64 `json:"shm_bytes"`
	// Access is what lets the user in. The agent writes it to a directory it
	// mounts read-only at ComputeContainerAccessDir and rewrites it in place: a
	// change needs no restart, and a committed image does not contain it.
	Access ComputeContainerAccess `json:"access"`
	// Reach is what this one reaches instead of what ComputeContainerNetwork
	// says; nil for that. It can change while the container runs.
	Reach *ComputeContainerReach `json:"reach,omitempty"`

	// Snapshot asks for the container to be committed to an image; nil
	// for none. The agent commits once per Snapshot.Seq and reports the
	// outcome with that Seq; a body still carrying a Seq the agent already
	// reported is not committed again.
	Snapshot *ComputeContainerSnapshot `json:"snapshot,omitempty"`
}

// ComputeContainerHostNetwork is what a container on its node's own network has
// to do with others. All of it but Address and RDMA can change while the container
// runs.
type ComputeContainerHostNetwork struct {
	// Address is the node's address the peers use; the container's SSH server
	// listens there too, on ComputeContainerSSHPort.
	Address string `json:"address"`
	// RDMA gives the container the node's RDMA devices.
	RDMA bool `json:"rdma,omitempty"`
	// Peers are the containers it belongs together with, itself included. It
	// reaches the nodes of these and of no others that have one.
	Peers []ComputeContainerPeer `json:"peers,omitempty"`
	// PeerKey is the private SSH key, in PEM, they log in to each other with.
	// At Address nobody else can: users come through the platform's gateway.
	PeerKey string `json:"peer_key,omitempty"`
}

// ComputeContainerPeer is a container on its node's network.
type ComputeContainerPeer struct {
	// Name is what the others call it (ssh <name>).
	Name    string `json:"name"`
	Address string `json:"address"`
	// HostKey is the public key of its SSH server, as authorized_keys has one.
	HostKey string `json:"host_key"`
	// NodeAddresses are all addresses of its node.
	NodeAddresses []string `json:"node_addresses,omitempty"`
}

// ComputeContainerMount is a directory below a storage's root, bound at Target.
type ComputeContainerMount struct {
	StorageID uint   `json:"storage_id"`
	Rel       string `json:"rel"`
	Target    string `json:"target"`
	ReadOnly  bool   `json:"read_only,omitempty"`
	// Volume marks the compute container's data volume: the agent creates it
	// when missing, measures its size, and holds it to LimitBytes (0: none)
	// as its Format (ComputeContainerVolume*) can.
	Volume     bool   `json:"volume,omitempty"`
	Format     string `json:"format,omitempty"`
	LimitBytes int64  `json:"limit_bytes,omitempty"`
}

// How a data volume keeps its files, fixed when it is made.
const (
	// ComputeContainerVolumeDirectory: a directory of the storage. LimitBytes
	// holds where the file system has project quotas.
	ComputeContainerVolumeDirectory = "directory"
	// ComputeContainerVolumeDisk: a disk image of LimitBytes in that directory.
	// It holds on any storage, grows and never shrinks, and one node has it
	// at a time.
	ComputeContainerVolumeDisk = "disk"
)

// ComputeContainerModelMount is a platform model's directory on the node.
type ComputeContainerModelMount struct {
	Name     string `json:"name"`
	HostPath string `json:"host_path"`
	Target   string `json:"target"`
}

// ComputeContainerAccessDir is where a container finds its
// ComputeContainerAccess, one file each: authorized_keys (one key a line),
// ssh_host_key, web_password_hash. One on its node's network also has peer_key,
// ssh_config and known_hosts, for ssh to its peers, and ssh_listen, the further
// address its SSH server listens on.
const ComputeContainerAccessDir = "/etc/gpuworks/access"

// ComputeContainerAccess is what lets the user in.
type ComputeContainerAccess struct {
	AuthorizedKeys []string `json:"authorized_keys,omitempty"`
	// SSHHostKey is the private host key of the container's SSH server, in
	// PEM. It is the container's as long as it exists, wherever it runs.
	SSHHostKey string `json:"ssh_host_key,omitempty"`
	// WebPasswordHash is the web interface's login password as an encoded
	// argon2id hash ("$argon2id$v=…"), which JupyterLab and code-server both
	// check, empty for none.
	WebPasswordHash string `json:"web_password_hash,omitempty"`
}

// ComputeContainerNetwork is the network of a node's compute containers
// (DesiredState.ComputeContainerNetwork): what they may not reach, and the server's
// own TCP ports when it runs on this node.
type ComputeContainerNetwork struct {
	// Pool is the IPv4 prefix the node takes the compute containers' own subnet from
	// when it creates their network.
	Pool string `json:"pool,omitempty"`
	// What those reach that have no ComputeContainer.Reach.
	ComputeContainerReach
	NodePorts []int `json:"node_ports,omitempty"`
	// Machines are the addresses of the nodes that have a container on their
	// own network (ComputeContainer.HostNetwork). No compute container but its
	// peers reaches one.
	Machines []string `json:"machines,omitempty"`
}

// ComputeContainerReach is what compute containers may not reach.
type ComputeContainerReach struct {
	// Allow are the prefixes they reach although Deny covers them. An agent
	// that does not know Allow keeps to Deny alone, which only denies more.
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// ComputeContainerSnapshot is one snapshot the server asks for.
type ComputeContainerSnapshot struct {
	Seq int64 `json:"seq"`
	// Ref is the image reference to commit to (ComputeContainerSnapshotRef).
	Ref string `json:"ref"`
	// MaxBytes caps the resulting image's size: the agent refuses before
	// committing when the container's writable layer plus its image
	// already exceed it, and removes the image after committing when it
	// is larger (ErrorComputeContainerSnapshotTooLarge).
	MaxBytes int64 `json:"max_bytes"`
}

// computeContainerImageRegistry is the registry of the images made of compute
// containers. No such registry exists: they are never pushed or pulled.
const computeContainerImageRegistry = "gpuworks.local"

// IsComputeContainerImage reports whether ref names an image made of a compute
// container. It holds what a user kept in there, so only the compute containers
// code runs one, after the server checked whose it is.
func IsComputeContainerImage(ref string) bool {
	registry, _, found := strings.Cut(strings.TrimSpace(ref), "/")
	return found && strings.EqualFold(registry, computeContainerImageRegistry)
}

// ComputeContainerSnapshotRepository is the local repository every snapshot
// image is committed to: ComputeContainerSnapshotRepository + ":" + <compute
// container ID> + "-" + <seq>, never pushed anywhere
// (ComputeContainerSnapshotRef).
const ComputeContainerSnapshotRepository = computeContainerImageRegistry + "/compute-container-snapshot"

// ComputeContainerBindingRepository holds the images a rebind commits a stopped
// container's writable layer to: ComputeContainerBindingRepository + ":" +
// <compute container ID> + "-b" + <binding>. The agent removes the previous one
// when it rebinds again and every one of a compute container when it is deleted.
const ComputeContainerBindingRepository = computeContainerImageRegistry + "/compute-container-binding"

// ComputeContainerStatus is one compute container's observed state.
type ComputeContainerStatus struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Generation and Binding are the container's (0 while none exists).
	Generation int64 `json:"generation,omitempty"`
	Binding    int64 `json:"binding,omitempty"`
	// Start is the body's Start the agent acted on (ComputeContainer.Start).
	Start int64 `json:"start,omitempty"`
	// Container: the agent saw the container of Generation on the node when it
	// reported (the server then knows the generation was created:
	// ComputeContainer.Created). A stopped compute container whose container
	// was never made, or was just discarded by a recreate, reports without it.
	Container bool `json:"container,omitempty"`
	// Code is a stable failure code when State is failed
	// (ErrorComputeContainer*); Message the English detail, a fallback.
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
	Snapshot *ComputeContainerSnapshotStatus `json:"snapshot,omitempty"`
	// ProgramExitCode is how the program of the running container ended
	// (ComputeContainer.RunProgram), nil while it runs or none was started.
	ProgramExitCode *int `json:"program_exit_code,omitempty"`
	// CPU and memory of the running container, when the runtime reports
	// them (nil otherwise).
	CPUPercent  *float64 `json:"cpu_percent,omitempty"`
	MemoryBytes *int64   `json:"memory_bytes,omitempty"`
	// SystemDiskBytes is the writable layer's size, VolumeBytes the data
	// volume's, measured now and then (nil otherwise); VolumeQuota says the
	// volume cannot grow over its limit.
	SystemDiskBytes *int64 `json:"system_disk_bytes,omitempty"`
	VolumeBytes     *int64 `json:"volume_bytes,omitempty"`
	VolumeQuota     bool   `json:"volume_quota,omitempty"`
	// Unisolated is why the container's network rules are not in force on
	// this node (ErrorComputeContainerUnisolated's English detail), "" when they are.
	Unisolated string `json:"unisolated,omitempty"`
	// LimitsHidden is which of the machine's numbers programs in the running
	// container read in place of its own (ComputeContainerLimitsHidden*), for
	// want of an lxcfs on the node; "" for none, or not known. The limits hold
	// all the same.
	LimitsHidden string `json:"limits_hidden,omitempty"`
}

// What a container without lxcfs, or with one that leaves out the CPU limit,
// reads of the machine (ComputeContainerStatus.LimitsHidden).
const (
	ComputeContainerLimitsHiddenAll = "cpu_memory"
	ComputeContainerLimitsHiddenCPU = "cpu"
)

// Snapshot outcomes (ComputeContainerSnapshotStatus.State).
const (
	ComputeContainerSnapshotRunning   = "running"
	ComputeContainerSnapshotSucceeded = "succeeded"
	ComputeContainerSnapshotFailed    = "failed"
)

// ComputeContainerSnapshotStatus is a snapshot's outcome on the node.
type ComputeContainerSnapshotStatus struct {
	Seq   int64  `json:"seq"`
	State string `json:"state"`
	Ref   string `json:"ref,omitempty"`
	// ImageID is the committed image's ID, SizeBytes its size.
	ImageID   string `json:"image_id,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
}

// ComputeContainer failure codes (ComputeContainerStatus.Code, the snapshot's Code,
// and the ones the server sets).
const (
	// ErrorComputeContainerLost: the container of a compute container that was
	// created is gone; the platform never creates it again (the user's
	// files were in it). Delete the compute container, or recreate it.
	ErrorComputeContainerLost = "COMPUTE_CONTAINER_LOST"
	// ErrorComputeContainerStart: the container could not be created or started.
	ErrorComputeContainerStart = "COMPUTE_CONTAINER_START_FAILED"
	// ErrorComputeContainerDevices: the cards could not be granted.
	ErrorComputeContainerDevices = "COMPUTE_CONTAINER_DEVICES_FAILED"
	// ErrorComputeContainerExited: the container exited by itself while it was
	// to run (the message names its exit code); its files are kept, start
	// it again.
	ErrorComputeContainerExited = "COMPUTE_CONTAINER_EXITED"
	// ErrorComputeContainerMove: the files of the compute container it moves
	// from did not arrive; those are kept, start it to try again.
	ErrorComputeContainerMove = "COMPUTE_CONTAINER_MOVE_FAILED"
	// ErrorComputeContainerRebind: committing the stopped container to change its
	// cards failed; the container is kept as it was.
	ErrorComputeContainerRebind = "COMPUTE_CONTAINER_REBIND_FAILED"
	// ErrorComputeContainerRuntimeUnsupported: the node's runtime cannot run
	// compute containers.
	ErrorComputeContainerRuntimeUnsupported = "COMPUTE_CONTAINER_RUNTIME_UNSUPPORTED"
	// ErrorComputeContainerImagePull: the image could not be pulled.
	ErrorComputeContainerImagePull = "COMPUTE_CONTAINER_IMAGE_PULL_FAILED"
	// ErrorComputeContainerMount: a directory could not be mounted.
	ErrorComputeContainerMount = "COMPUTE_CONTAINER_MOUNT_FAILED"
	// ErrorComputeContainerStorageNotReady: a storage it mounts is not mounted
	// on the node yet; the start waits for it (a warning, never a failure).
	ErrorComputeContainerStorageNotReady = "COMPUTE_CONTAINER_STORAGE_NOT_READY"
	// ErrorComputeContainerNetwork: the compute containers' network could not
	// be made.
	ErrorComputeContainerNetwork = "COMPUTE_CONTAINER_NETWORK_FAILED"
	// ErrorComputeContainerOOM: the container was killed at its memory limit.
	ErrorComputeContainerOOM = "COMPUTE_CONTAINER_OOM_KILLED"
	// ErrorComputeContainerUnisolated: the node could not put the containers'
	// network rules in force (a warning, never a failure).
	ErrorComputeContainerUnisolated = "COMPUTE_CONTAINER_UNISOLATED"
	// ErrorComputeContainerNotRunning, ErrorComputeContainerPortRefused: a
	// tunnel was not opened: the container does not run, or nothing listens on
	// the port.
	ErrorComputeContainerNotRunning  = "COMPUTE_CONTAINER_NOT_RUNNING"
	ErrorComputeContainerPortRefused = "COMPUTE_CONTAINER_PORT_REFUSED"
	// ErrorComputeContainerSnapshotUnsupported: the node's runtime cannot commit
	// a container to an image.
	ErrorComputeContainerSnapshotUnsupported = "COMPUTE_CONTAINER_SNAPSHOT_UNSUPPORTED"
	// ErrorComputeContainerSnapshotTooLarge: the snapshot would exceed (or
	// exceeded) {max_bytes}; {size_bytes} is the size found.
	ErrorComputeContainerSnapshotTooLarge = "COMPUTE_CONTAINER_SNAPSHOT_TOO_LARGE"
	// ErrorComputeContainerSnapshotFailed: the commit failed.
	ErrorComputeContainerSnapshotFailed = "COMPUTE_CONTAINER_SNAPSHOT_FAILED"
	// ErrorComputeContainerModelUnavailable: a platform model the compute container
	// mounts is not readable on its node (not there, not ready, or its
	// directory gone): the start fails instead of binding a missing path.
	ErrorComputeContainerModelUnavailable = "COMPUTE_CONTAINER_MODEL_UNAVAILABLE"
	// ErrorComputeContainerNodeLost: the node was deleted with the compute
	// container on it (a forced node delete).
	ErrorComputeContainerNodeLost = "COMPUTE_CONTAINER_NODE_LOST"
	// ErrorComputeContainerWaitTimeout: a start waited {seconds} for its cards
	// and they did not come free; the compute container is stopped again (a stop
	// reason).
	ErrorComputeContainerWaitTimeout = "COMPUTE_CONTAINER_WAIT_TIMEOUT"
	// ErrorComputeContainerIdle: the platform stopped it after it was idle for as
	// long as the site allows (a stop reason: the state is stopped).
	ErrorComputeContainerIdle = "COMPUTE_CONTAINER_IDLE_STOPPED"
)

// ComputeContainerSnapshotRef is the image reference snapshot seq of compute
// container id is committed to.
func ComputeContainerSnapshotRef(id string, seq int64) string {
	return ComputeContainerSnapshotRepository + ":" + id + "-" + strconv.FormatInt(seq, 10)
}

// ComputeContainerBindingImage is the image a rebind of compute container id to
// binding commits the stopped container to.
func ComputeContainerBindingImage(id string, binding int64) string {
	return ComputeContainerBindingRepository + ":" + id + "-b" + strconv.FormatInt(binding, 10)
}
