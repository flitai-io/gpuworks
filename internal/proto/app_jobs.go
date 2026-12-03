package proto

import "regexp"

// Job runs: one execution of an app's job (a compose service with profiles
// and x-gpuworks.job) on cards the server allocated. The server hands a node
// every job run placed on it, complete (AppJobRun); the agent creates one
// container per run, never a second one for the same run, and reports
// AppJobRunStatus. The verdict is the container's exit code.

// CapAppJobs: the agent runs AppJobRun entries and reports AppJobRunStatus.
// The server places a job run only on a node that advertises it; an agent
// that runs app instances but predates job runs would drop the field without
// a word.
const CapAppJobs = "apps.jobs"

// CapAppJobRanks: the agent runs one rank of a multi-node job run
// (AppJobRun.Ranks > 1): it holds the container back while WaitForRanks
// says the other ranks are not ready, reporting AppJobReady once its image
// is pulled, and gives the container ShmBytes and DockerArgs. The server
// places a rank of a multi-node run only on a node that advertises it; an
// agent with CapAppJobs alone runs single-node runs only.
const CapAppJobRanks = "apps.jobs.ranks"

// CapAppJobLogsAnswer: asked for a job run's logs on a logtail stream whose
// header sets LogAnswer, the agent first writes one AppLogsAnswer JSON line
// and only then, when it has no code, the log bytes. The server reads the
// answer only from an agent that advertises this; any other agent's stream
// is the log bytes alone.
const CapAppJobLogsAnswer = "apps.jobs.logs_answer"

// AppLogsAnswer opens an answered logtail stream (CapAppJobLogsAnswer). Code
// is empty when the logs follow; otherwise nothing follows and Code says
// why: ErrorAppJobLogsNone or ErrorAppJobLogsUnavailable (Message is then
// the English detail). The server answers the console with the same codes,
// with params id and rank.
type AppLogsAnswer struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Codes of AppLogsAnswer.
const (
	// ErrorAppJobLogsNone: rank {rank} of job run {id} has no logs: its
	// container does not exist on the node - it was never created (its
	// image could not be pulled, its mounts or cards could not be
	// prepared) or it is gone.
	ErrorAppJobLogsNone = "APP_JOB_LOGS_NONE"
	// ErrorAppJobLogsUnavailable: the node of rank {rank} of job run {id}
	// could not read its logs (no container runtime, the runtime failed).
	ErrorAppJobLogsUnavailable = "APP_JOB_LOGS_UNAVAILABLE"
)

// TStatusAppJob carries one AppJobRunStatus (agent -> server).
const TStatusAppJob = "status.app_job"

// AppJobContainerPrefix names every job run's container:
// AppJobContainerPrefix + run ID, followed by "-r" + rank for a rank of a
// run over several nodes (two logical nodes sharing one container runtime
// may hold two ranks of one run). It is neither the instance prefix
// ("gpuworks-") nor AppContainerPrefix, so neither sweep takes a job's
// container for one of its own; the apps orphan sweep removes the ones no
// run lists, under the same rule as app containers.
const AppJobContainerPrefix = "gwjob-"

// appJobRunIDPattern is a job run ID: "jobrun-" + 12 lowercase hex.
var appJobRunIDPattern = regexp.MustCompile(`^jobrun-[0-9a-f]{12}$`)

// ValidAppJobRunID reports whether id is a well-formed job run ID. Anything
// else is refused where an ID names a container, a file or a log stream; it
// never matches an app instance ID or an instance UUID.
func ValidAppJobRunID(id string) bool { return appJobRunIDPattern.MatchString(id) }

// DefaultAppJobCancelGrace is how long a canceled job run has between
// SIGTERM and SIGKILL when the run names none.
const DefaultAppJobCancelGrace = 30

// AppJobRun is one job run a node holds. A run that is not Done is to be
// brought to its end: its container created once (an existing one, for the
// same ID, is adopted and never recreated) and its exit reported. A Done run
// has ended as far as the server is concerned: the agent starts nothing for
// it and stops its container if one still runs, but keeps an exited
// container (its logs) until the run leaves the desired state.
type AppJobRun struct {
	// ID is the run's ID (ValidAppJobRunID); it names the container
	// (AppJobContainerPrefix).
	ID string `json:"id"`
	// Instance is the app instance the run belongs to, App and Job the app
	// and the job's service name: labels and logs only.
	Instance string `json:"instance"`
	App      string `json:"app"`
	Job      string `json:"job"`
	// Done: the run has ended on the server (finished, canceled before it
	// started, or failed for a reason the server found). Only ID matters.
	Done bool `json:"done,omitempty"`
	// Started: the server has seen this run's container running. An agent
	// that finds no container for a started run reports
	// ErrorAppJobContainerLost and never creates one: the job would run a
	// second time.
	Started bool `json:"started,omitempty"`
	// Cancel asks for the run to end: SIGTERM, CancelGraceSeconds, then
	// SIGKILL. A run canceled before its container exists never starts.
	Cancel             bool `json:"cancel,omitempty"`
	CancelGraceSeconds int  `json:"cancel_grace_seconds,omitempty"`

	Image               string               `json:"image,omitempty"`
	ImagePullCandidates []ImagePullCandidate `json:"image_pull_candidates,omitempty"`
	// Entrypoint and Command follow compose, as in AppDesiredState.
	Entrypoint []string          `json:"entrypoint,omitempty"`
	Command    []string          `json:"command,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	// Mounts are the instance's data directories, exactly as its resident
	// service binds them.
	Mounts []AppMount `json:"mounts,omitempty"`
	// GPUIndexes are the cards the run holds, granted through the node's
	// device injection; GPUIdents their hardware identities, in the same
	// order, when the server knows them. Empty for a CPU-only job.
	GPUIndexes []int    `json:"gpu_indexes,omitempty"`
	GPUIdents  []string `json:"gpu_idents,omitempty"`
	// HostNetwork: the job asked for the node's network (network: host). A
	// job without it runs in the runtime's default network.
	HostNetwork bool `json:"host_network,omitempty"`
	// ShmBytes is the size of the container's /dev/shm (the service's
	// shm_size); 0 keeps the runtime's default.
	ShmBytes int64 `json:"shm_bytes,omitempty"`

	// Ranks is how many nodes the run spans (0 or 1: one) and Rank this
	// node's place among them, 0 being the master. Each node of a run gets
	// its own body; Env carries the rank variables (NNODES, NODE_RANK,
	// NODE_ADDR, MASTER_ADDR, MASTER_PORT) and the compute network's
	// selection for the collective library.
	Rank  int `json:"rank,omitempty"`
	Ranks int `json:"ranks,omitempty"`
	// WaitForRanks: not every rank's node is ready yet. The agent pulls the
	// image and prepares the mounts, reports AppJobReady and creates the
	// container only once a body without it arrives, so the ranks start
	// within moments of each other.
	WaitForRanks bool `json:"wait_for_ranks,omitempty"`
	// DockerArgs are the container options the run's compute network needs
	// (the RDMA devices and limits on a host RDMA network), as the server
	// resolved them for an inference rank on the same network.
	DockerArgs []string `json:"docker_args,omitempty"`
	// Privileged runs the container privileged: the job declares it and an
	// administrator granted it. The cards it holds are still granted the
	// usual way. A runtime that cannot run a privileged container fails the
	// run with ErrorAppPrivilegedUnsupported; an agent that predates the
	// field runs it unprivileged. A privileged container sees every card of
	// the host, so its cards' visibility variables name their host
	// identities (CapAppJobModels and later agents).
	Privileged bool `json:"privileged,omitempty"`

	// EndpointPort is the port of the run's node-local endpoint on this
	// node (the gateway, calls and the platform API, as an instance's
	// GatewayPort is), 0 for none. The agent listens on the loopback while
	// the run has not ended and carries every connection to the server on a
	// gateway stream whose Ref is the run's ID (CapAppJobEndpoint).
	EndpointPort int `json:"endpoint_port,omitempty"`
	// ModelMounts are the models the run's model parameters name, each
	// bound read-only at its target (CapAppJobModels).
	ModelMounts []AppJobModelMount `json:"model_mounts,omitempty"`
}

// CapAppJobEndpoint: the agent serves a job run's node-local endpoint
// (AppJobRun.EndpointPort), opening gateway streams with the run's ID as
// their Ref. The server gives a run whose job declares gateway, calls or a
// platform API only to a node that advertises it.
const CapAppJobEndpoint = "apps.jobs.endpoint"

// CapAppJobModels: the agent binds AppJobRun.ModelMounts, reads the job's
// progress file (AppJobRunStatus.ProgressFile), captures an exited job's
// log before removing its container, and names the host identities of a
// privileged job's cards. The server places a run that takes a model only
// on a node that advertises it.
const CapAppJobModels = "apps.jobs.models"

// AppJobModelMount is one model a job run reads: the host directory the
// server resolved on this node (a local storage's directory or a shared
// storage's mount below this node's mount point), bound read-only at
// Target (appspec.ModelMountPath of its parameter).
type AppJobModelMount struct {
	Param    string `json:"param"`
	HostPath string `json:"host_path"`
	Target   string `json:"target"`
}

// The progress file of a job run (docs/reference/app-format.md "Progress
// file"): the agent sets GPUWORKS_PROGRESS_FILE to AppJobProgressName in
// the run's result directory; while the container runs it reads the file
// when its modification time changes, no more often than
// AppJobProgressEvery, at most AppJobProgressMax bytes, and sends it when
// its content changed; once the container exited it reads it a last time
// and sends it, if changed, with the final state. The server checks it.
const (
	AppJobProgressName  = "progress.json"
	AppJobProgressMax   = 4 << 10
	AppJobProgressEvery = 5 // seconds
)

// AppJobLogMax bounds the log an agent keeps of an exited job run's
// container (its last bytes) once the container is removed.
const AppJobLogMax = 10 << 20

// The result file of a job run (docs/reference/app-format.md "Result
// file"): the agent binds a directory of its own into the container at
// AppJobResultDir and sets GPUWORKS_RESULT_FILE to AppJobResultName in it;
// once the container exited it reads the file, at most AppJobResultMax
// bytes, and sends it with the run's final status for the server to check.
const (
	AppJobResultDir  = "/run/gpuworks-result"
	AppJobResultName = "result.json"
	AppJobResultMax  = 64 << 10
)

// Why a node sends no result file of a run that wrote one
// (AppJobRunStatus.ResultError).
const (
	// AppJobResultTooLarge: the file is above AppJobResultMax bytes.
	AppJobResultTooLarge = "too_large"
	// AppJobResultUnreadable: the file is there but could not be read.
	AppJobResultUnreadable = "unreadable"
)

// Job run states. Pending is the server's (not yet reported by its node);
// canceling is the server's too (a cancel asked for and not yet carried
// out). The others are what the node reports; succeeded, failed and
// canceled are final.
const (
	// AppJobWaiting: the server's; the run waits for its cards (it was
	// created with a wait) and holds nothing. No node has it.
	AppJobWaiting = "waiting"
	AppJobPending = "pending"
	AppJobPulling = "pulling"
	// AppJobReady: one rank of a multi-node run has its image and waits
	// for the other ranks (WaitForRanks).
	AppJobReady     = "ready"
	AppJobRunning   = "running"
	AppJobCanceling = "canceling"
	AppJobSucceeded = "succeeded"
	AppJobFailed    = "failed"
	AppJobCanceled  = "canceled"
)

// AppJobRunFinal reports whether state is a final job run state.
func AppJobRunFinal(state string) bool {
	return state == AppJobSucceeded || state == AppJobFailed || state == AppJobCanceled
}

// AppJobRunStatus is one job run's observed state.
type AppJobRunStatus struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// ExitCode is the container's exit code once it exited; nil while it
	// runs and when it never ran.
	ExitCode *int `json:"exit_code,omitempty"`
	// Code is a stable failure code when State is failed (ErrorAppJob*, or
	// an app code such as ErrorAppImagePull); Message the English detail, a
	// fallback only.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	// Pull progress while State is pulling.
	Progress   float64 `json:"progress,omitempty"`
	BytesDone  int64   `json:"bytes_done,omitempty"`
	BytesTotal int64   `json:"bytes_total,omitempty"`
	// ResultFile is the job's result file as it wrote it (at most
	// AppJobResultMax bytes), sent with a final state once the container
	// exited; nil when it wrote none. ResultError says why a file that is
	// there is not sent (AppJobResult*). The server checks the file; the
	// exit code stays the run's verdict.
	ResultFile  []byte `json:"result_file,omitempty"`
	ResultError string `json:"result_error,omitempty"`
	// ProgressFile is the job's progress file as it last wrote it (at most
	// AppJobProgressMax bytes), sent with a running state when its content
	// changed, and once more with the final state when it changed after the
	// last running report; nil when it did not. The server checks it and
	// keeps the latest snapshot; a status carrying only progress is
	// announced to no one.
	ProgressFile []byte `json:"progress_file,omitempty"`
}

// Job run failure codes (AppJobRunStatus.Code, and the ones the server sets).
// An image that cannot be pulled is ErrorAppImagePull, a data directory that
// cannot be prepared ErrorAppMount, a runtime that runs no containers
// ErrorAppRuntimeUnsupported.
const (
	// ErrorAppJobExited: the job exited with a non-zero code (param
	// exit_code).
	ErrorAppJobExited = "APP_JOB_EXITED"
	// ErrorAppJobOOMKilled: the runtime killed the job for running out of
	// memory (param exit_code).
	ErrorAppJobOOMKilled = "APP_JOB_OOM_KILLED"
	// ErrorAppJobStart: the runtime refused to create or start the job's
	// container.
	ErrorAppJobStart = "APP_JOB_START_FAILED"
	// ErrorAppJobDevices: the node could not grant the job its cards.
	ErrorAppJobDevices = "APP_JOB_DEVICES_FAILED"
	// ErrorAppJobContainerLost: the job's container was gone before its exit
	// was seen; the job is not run a second time.
	ErrorAppJobContainerLost = "APP_JOB_CONTAINER_LOST"
	// ErrorAppJobNodeLost: the job's node stayed offline past the grace a
	// lost node is given, or was deleted (param node).
	ErrorAppJobNodeLost = "APP_JOB_NODE_LOST"
	// ErrorAppJobContentChanged: the app was imported again with other
	// content before the job's container was created; the job did not run.
	ErrorAppJobContentChanged = "APP_JOB_CONTENT_CHANGED"
	// ErrorAppJobStartTimeout: not every rank of a multi-node run was
	// running within the start timeout (param minutes); the ranks that
	// started are canceled.
	ErrorAppJobStartTimeout = "APP_JOB_START_TIMEOUT"
	// ErrorAppPrivilegedUnsupported: the node's runtime cannot run a
	// privileged container (only docker and nerdctl can).
	ErrorAppPrivilegedUnsupported = "APP_PRIVILEGED_UNSUPPORTED"
	// ErrorAppJobWaitTimeout: the run waited for its cards for its whole
	// wait (param seconds) and never got them.
	ErrorAppJobWaitTimeout = "APP_JOB_WAIT_TIMEOUT"
	// ErrorAppJobModelMount: the node could not bind a model a parameter
	// names: its directory is gone or not a directory. Stored with the
	// code and message alone, it has no parameters; the message names the
	// parameter and the path.
	ErrorAppJobModelMount = "APP_JOB_MODEL_MOUNT_FAILED"
	// ErrorAppJobEndpoint: the node could not open the run's node-local
	// endpoint. Stored with the code and message alone, it has no
	// parameters; the message names the port and the error.
	ErrorAppJobEndpoint = "APP_JOB_ENDPOINT_FAILED"
)
