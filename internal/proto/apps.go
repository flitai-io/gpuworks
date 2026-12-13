package proto

import "regexp"

// Apps: long-running containers a node runs for tools the platform does not
// build itself. The server decides what runs where and hands each node a
// complete AppDesiredState; the agent knows nothing about any one app, so a
// new app needs no agent release.

// CapApps: the agent runs AppDesiredState and reports AppStatus. The server
// places an app only on a node that advertises it (an older agent would drop
// the field without a word). An agent whose runtime is the host-process driver
// does not advertise it.
const CapApps = "apps"

// CapAppsSandbox: the agent can give an app a restricted Docker API endpoint
// (AppDesiredState.Sandbox). Advertised only when the node's runtime is docker
// and the daemon socket is local.
const CapAppsSandbox = "apps.sandbox"

// TStatusApp carries one AppStatus (agent -> server).
const TStatusApp = "status.app"

// StreamGateway is opened by the agent on its data lane (on the ctrl session
// when the node has no data lane) for every connection an app makes to its
// node-local gateway endpoint. Header Ref = the app instance ID. The server
// serves the stream as one HTTP connection with its /v1 gateway; the app
// authenticates with its own gateway key like any client. ADR 0024 applies as
// for server-opened data streams: a detached data lane is waited for, never
// replaced by ctrl.
const StreamGateway = "gateway"

// AppContainerPrefix names every app container: AppContainerPrefix + ID. It is
// not the "gpuworks-" prefix of instance containers, so instance orphan
// cleanup can never take an app container for one of its own.
const AppContainerPrefix = "gwapp-"

// appIDPattern is an app instance ID: "app-" + 12 lowercase hex.
var appIDPattern = regexp.MustCompile(`^app-[0-9a-f]{12}$`)

// ValidAppID reports whether id is a well-formed app instance ID. Anything
// else is refused where an ID names a container, a file or a log stream; it
// never matches an instance UUID.
func ValidAppID(id string) bool { return appIDPattern.MatchString(id) }

// SandboxLabel is the label the restricted Docker endpoint puts on every
// container it creates, valued with the app instance ID.
const SandboxLabel = "ai.gpuworks.app-instance"

// AppDesiredState is one app instance a node should run, complete: the agent
// does not consult any catalog.
type AppDesiredState struct {
	// ID is the app instance ID ("app-" + 12 hex), stable for the instance's
	// life; the container is AppContainerPrefix + ID.
	ID string `json:"id"`
	// App is the catalog entry name, for logs and the container's labels only.
	App string `json:"app"`
	// Running: false keeps the instance (its ports, its data) but stops the
	// container. A removed instance leaves the desired state (RemovedApps).
	Running bool `json:"running"`
	// Generation increases whenever the server wants the container recreated
	// (restart, a changed image or environment). The agent recreates a running
	// container whose generation label differs.
	Generation int64  `json:"generation"`
	Image      string `json:"image"`
	// ImagePullCandidates is the pull plan for Image under the node's pull
	// settings, as for instances.
	ImagePullCandidates []ImagePullCandidate `json:"image_pull_candidates,omitempty"`
	// Entrypoint and Command follow compose: an Entrypoint replaces the
	// image's ENTRYPOINT (and drops its CMD); a Command replaces the image's
	// CMD, so with no Entrypoint it runs as the arguments of the image's own
	// ENTRYPOINT. Empty keeps the image's.
	Entrypoint []string          `json:"entrypoint,omitempty"`
	Command    []string          `json:"command,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	// Mounts are storage directories bound into the container, each inside
	// the app's data directory (AppDataRel). The agent resolves each against
	// the storage root on this node, creates it (0775) when missing whether or
	// not the container binds it read-only, and refuses one outside the app's
	// data directory or resolving outside the root.
	Mounts []AppMount `json:"mounts,omitempty"`
	// WebPort is where the app serves its web UI on the node's loopback (the
	// container runs in the host network); 0 = no web UI.
	WebPort int `json:"web_port,omitempty"`
	// HealthPath is probed on WebPort; empty = the port accepting a TCP
	// connection is healthy.
	HealthPath string `json:"health_path,omitempty"`
	// GatewayPort is the node-local gateway endpoint the agent listens on
	// (127.0.0.1) for this app; 0 = none.
	GatewayPort int `json:"gateway_port,omitempty"`
	// Sandbox asks for a restricted Docker API endpoint inside the container
	// at SandboxSocketDir/docker.sock with DOCKER_HOST set; ignored (and
	// reported unavailable) on a node without CapAppsSandbox.
	Sandbox bool `json:"sandbox,omitempty"`
	// SandboxLimits bound every sandbox container (applied when the request
	// asks for less or nothing).
	SandboxLimits *SandboxLimits `json:"sandbox_limits,omitempty"`
	// ShmBytes is the size of the container's /dev/shm (the service's
	// shm_size); 0 keeps the runtime's default. Part of what the
	// generation names: a change reaches the container when it is
	// recreated.
	ShmBytes int64 `json:"shm_bytes,omitempty"`
	// Privileged runs the container privileged (the app declares it and an
	// administrator granted it). A runtime that cannot fails the instance
	// with ErrorAppPrivilegedUnsupported. Part of what the generation names.
	Privileged bool `json:"privileged,omitempty"`
}

// SandboxSocketDir is where the sandbox endpoint's socket appears inside an
// app container (the directory is bound, not the socket, so a restarted agent
// listening anew is still reached).
const SandboxSocketDir = "/run/gpuworks-sandbox"

// SandboxLimits bound a sandbox container.
type SandboxLimits struct {
	MemoryBytes int64 `json:"memory_bytes"`
	NanoCPUs    int64 `json:"nano_cpus"`
	PidsLimit   int64 `json:"pids_limit"`
	// MaxContainers caps the app's live sandbox containers at once.
	MaxContainers int `json:"max_containers"`
}

// AppMount binds a directory of a storage into an app container.
type AppMount struct {
	StorageID uint   `json:"storage_id"`
	Rel       string `json:"rel"` // clean, relative to the storage root
	Target    string `json:"target"`
	ReadOnly  bool   `json:"read_only,omitempty"`
}

// App states as the agent reports them.
const (
	AppPulling  = "pulling"
	AppStarting = "starting"
	AppRunning  = "running"
	AppStopped  = "stopped"
	AppFailed   = "failed"
	AppRemoving = "removing"
)

// Steps of a starting instance (AppStatus.Step): what the agent is doing
// while State is starting.
const (
	// AppStepCreating: the image is there; the container is being created.
	AppStepCreating = "creating_container"
	// AppStepAwaitingHealth: the container runs; the agent probes its
	// health path (or its web port) until it answers.
	AppStepAwaitingHealth = "awaiting_health"
)

// AppProbe is what the health probe last saw: the HTTP status of the
// answer, or, when there was none, the class of the connection error. Both
// empty: the probe has not run yet.
type AppProbe struct {
	Status int    `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Connection error classes of a probe (AppProbe.Error).
const (
	// AppProbeRefused: nothing listens on the web port of the node's
	// loopback (the app listens on another port or another address).
	AppProbeRefused = "connection_refused"
	// AppProbeReset: the connection was closed before an HTTP answer.
	AppProbeReset = "connection_reset"
	// AppProbeTimeout: no answer within the probe's time limit.
	AppProbeTimeout = "timeout"
	// AppProbeOther: any other error.
	AppProbeOther = "other"
)

// AppStatus is one app instance's observed state.
type AppStatus struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Generation is the generation the observed container was created for.
	Generation int64 `json:"generation,omitempty"`
	// Code is a stable failure code (ErrorApp*) when State is failed; Message
	// is the English detail, a fallback only.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	// Step is what a starting instance is doing (AppStep*), "" otherwise.
	Step string `json:"step,omitempty"`
	// Probe is what the health probe last saw while Step is
	// AppStepAwaitingHealth, and, with ErrorAppUnhealthy, what it saw last
	// before the agent gave up; nil otherwise.
	Probe *AppProbe `json:"probe,omitempty"`
	// Pull progress while State is pulling.
	Progress   float64 `json:"progress,omitempty"`
	BytesDone  int64   `json:"bytes_done,omitempty"`
	BytesTotal int64   `json:"bytes_total,omitempty"`
	// Sandbox reports the endpoint: whether it is available on this node and,
	// when it is, the app's live sandbox containers.
	Sandbox *AppSandboxStatus `json:"sandbox,omitempty"`
}

// AppSandboxStatus describes an app's sandbox endpoint on its node.
type AppSandboxStatus struct {
	Available bool `json:"available"`
	// Reason says why it is not (e.g. "runtime nerdctl has no Docker API").
	Reason      string `json:"reason,omitempty"`
	Containers  int    `json:"containers"`
	MemoryBytes int64  `json:"memory_bytes"`
}

// App failure codes (AppStatus.Code), UPPER_SNAKE like every product code.
//
// A container the runtime refused to create or start fails an app instance,
// a job run and a workspace alike with the cause the runtime named, when it
// named one of ErrorAppImagePull, ErrorAppPortInUse, ErrorAppDiskFull,
// ErrorAppGPUDriverMismatch or ErrorAppGPURuntimeMissing; otherwise with its
// own start code (ErrorAppStart, ErrorAppJobStart, ErrorWorkspaceStart). The
// message is then the runtime's own words.
const (
	// ErrorAppImagePull: none of the image's pull candidates could be
	// pulled, or the runtime, creating the container, found the image
	// missing or its registry refused it.
	ErrorAppImagePull = "APP_IMAGE_PULL_FAILED"
	// ErrorAppMount: a storage mount could not be resolved or created, or it
	// resolves outside its storage.
	ErrorAppMount = "APP_MOUNT_FAILED"
	// ErrorAppPortInUse: WebPort or GatewayPort is already taken on the node,
	// or a host port the container publishes was taken as it was created.
	ErrorAppPortInUse = "APP_PORT_IN_USE"
	// ErrorAppDiskFull: the node's disk (the runtime's storage, or the
	// agent's own directory) ran out of space as the container was created.
	ErrorAppDiskFull = "APP_DISK_FULL"
	// ErrorAppGPUDriverMismatch: the node's NVIDIA userspace libraries are
	// another version than its loaded kernel module (NVML "driver/library
	// version mismatch": the libraries were upgraded, the module was not
	// reloaded), so no container with GPUs can start until the node is
	// rebooted or the module reloaded.
	ErrorAppGPUDriverMismatch = "APP_GPU_DRIVER_MISMATCH"
	// ErrorAppGPURuntimeMissing: the node's runtime cannot give a container
	// NVIDIA GPUs: no NVIDIA runtime or device driver is configured, or
	// nvidia-container-cli could not initialise.
	ErrorAppGPURuntimeMissing = "APP_GPU_RUNTIME_MISSING"
	// ErrorAppStart: the runtime refused the container, or it exited.
	ErrorAppStart = "APP_START_FAILED"
	// ErrorAppUnhealthy: the health probe never passed; AppStatus.Probe is
	// what it saw last. The container is left as it is, so its logs can be
	// read, until the next attempt (after a backoff), a restart, a stop or
	// the instance's removal replaces or removes it.
	ErrorAppUnhealthy = "APP_UNHEALTHY"
	// ErrorAppRuntimeUnsupported: the node's runtime cannot run app containers.
	ErrorAppRuntimeUnsupported = "APP_RUNTIME_UNSUPPORTED"
)
