package dto

import "time"

// Job runs (docs/how-to/run-apps.md): one execution of an app's job, on
// cards the server gives it, against an app instance's data.

// AppJobOptions is what the form that starts a run needs, computed by the
// server (GET /app-instances/{id}/job-options?job=NAME): the job with its
// parameters, and the nodes that can hold the instance's data, each with its
// idle cards and, when it cannot take the run now, why not.
//
// NodesMin and NodesMax are how many nodes a run of the job may span (1 and
// 1 for a job that runs on one node). NetworkGroups are, for a job that
// spans several, the sets of nodes that can reach each other for a run: the
// nodes on one compute network, or the nodes whose management network may
// carry compute traffic. A multi-node run takes all its nodes from one
// group ([] for a single-node job).
//
// GPUsMin is how many cards a run (each rank of it) holds at least;
// GPUsOptional says a run may hold none (a job whose minimum is 0): the
// form offers a node's idle cards to pick, none required, and the run is
// given the cards picked. A node with no idle card, or no card at all, can
// take such a run. GPUsDefault is the cards the form starts with:
// AppJobGPUsDefaultAllIdle (every idle card of the node, the all_idle rule)
// for a job that needs cards, AppJobGPUsDefaultNone (no card picked) for
// one whose cards are optional.
//
// ModelParams are the job's model parameters with the models a run may
// pick ([] for a job without any); a node option lists in MissingModels
// the parameters whose chosen model (the query's model=PARAM:ID) it cannot
// read. Wait says how long a run may wait for its cards and how many wait.
// CancelGraceSeconds is the job's grace between SIGTERM and SIGKILL.
type AppJobOptions struct {
	Job                AppJob               `json:"job"`
	GPUsMin            int                  `json:"gpus_min"`
	GPUsOptional       bool                 `json:"gpus_optional"`
	GPUsDefault        string               `json:"gpus_default"`
	NodesMin           int                  `json:"nodes_min"`
	NodesMax           int                  `json:"nodes_max"`
	NetworkGroups      []AppJobNetworkGroup `json:"network_groups"`
	Nodes              []AppJobNodeOption   `json:"nodes"`
	ModelParams        []AppJobModelParam   `json:"model_params"`
	Wait               AppJobWaitLimits     `json:"wait"`
	CancelGraceSeconds int                  `json:"cancel_grace_seconds"`
}

// The cards a run form starts with (AppJobOptions.GPUsDefault).
const (
	AppJobGPUsDefaultAllIdle = "all_idle"
	AppJobGPUsDefaultNone    = "none"
)

// AppJobNetworkGroup is one set of nodes that can run a multi-node job
// together: Key names it in each node's NetworkGroups ("network-<id>", or
// "management"); NetworkName and NetworkType are the network's.
type AppJobNetworkGroup struct {
	Key         string `json:"key"`
	NetworkName string `json:"network_name"`
	NetworkType string `json:"network_type"`
}

// AppJobNodeOption is one node a run of the job could use. Eligible says the
// run may be started there now; otherwise Reason says why not: "offline",
// "agent" (its agent runs no jobs), "storage" (the instance's storage is not
// ready there), "local" (the instance's data is on another node's local
// storage), "vendor" (none of its idle cards is of a vendor the job runs
// on), "memory" (too few of its idle cards have the memory the job needs)
// or "cards" (fewer idle cards than the job needs). Cards are its idle
// cards ([] for none), each eligible or not for the job.
//
// For a job that spans several nodes, MultiNodeReason says why an eligible
// node cannot be a rank of a run over several nodes ("" when it can):
// "agent" (its agent runs no ranks) or "vendor" (its cards' vendor runs no
// multi-node jobs). NetworkGroups are the keys of the groups it is in (see
// AppJobOptions.NetworkGroups; [] when none).
type AppJobNodeOption struct {
	NodeUUID        string       `json:"node_uuid"`
	NodeName        string       `json:"node_name"`
	Eligible        bool         `json:"eligible"`
	Reason          string       `json:"reason"`
	Cards           []AppJobCard `json:"cards"`
	MultiNodeReason string       `json:"multi_node_reason"`
	NetworkGroups   []string     `json:"network_groups"`
	// MissingModels are the model parameters whose chosen model this node
	// cannot read ([] when none, or none was chosen); with any, Eligible is
	// false and Reason "model".
	MissingModels []string `json:"missing_models"`
	// WaitEligible says a run that waits for its cards may be placed here:
	// the node can take a run now, or lacks only idle cards (reason
	// "cards"), which a wait waits for.
	WaitEligible bool `json:"wait_eligible"`
}

// AppJobCard is one idle card: its device index on the node, its model and
// its memory, and whether the job can use it; when it cannot, Reason says
// why ("vendor": not of a vendor the job runs on; "memory": less memory
// than the job needs).
type AppJobCard struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	MemoryBytes int64  `json:"memory_bytes"`
	Eligible    bool   `json:"eligible"`
	Reason      string `json:"reason"`
}

// AppJobRunCreateRequest starts a run of Job against the instance: Params
// are the job's parameters by name (a parameter left out takes its
// default); NodeUUID is the node to run on (the instance's node when
// empty); GPUIndexes the idle cards of that node to hold, at least the
// job's gpus ([] for a CPU-only job).
//
// Ranks, instead of NodeUUID and GPUIndexes, places a run over several
// nodes: rank i (0 the master) on Ranks[i].NodeUUID with those cards. Every
// rank names a node of its own and as many cards as rank 0, and there are
// the job's nodes_min to nodes_max ranks.
//
// GPUs, instead of GPUIndexes (here or in a rank), picks the cards by a
// rule when the run is claimed (AppJobGPURule); giving both is refused.
// Group puts the run in a run group of the instance
// ([a-z0-9][a-z0-9_-]{0,62}; "" for none).
//
// Wait, when set, lets a run whose cards are not available now wait for
// them up to TimeoutSeconds (1-86400) in state waiting, holding nothing,
// instead of being refused; without it a busy card is 409 as before.
type AppJobRunCreateRequest struct {
	Job        string                `json:"job"`
	Params     map[string]string     `json:"params"`
	NodeUUID   string                `json:"node_uuid"`
	GPUIndexes []int                 `json:"gpu_indexes"`
	GPUs       *AppJobGPURule        `json:"gpus,omitempty"`
	Ranks      []AppJobRankPlacement `json:"ranks,omitempty"`
	Group      string                `json:"group,omitempty"`
	Wait       *AppJobRunWait        `json:"wait,omitempty"`
}

// AppJobRunWait is how long a run may wait for its cards.
type AppJobRunWait struct {
	TimeoutSeconds int `json:"timeout_seconds"`
}

// AppJobRunQuery narrows a listing of an instance's runs: Limit (0: the
// default page), Before (the run after which the page starts), Group (one
// run group; "" any) and States (any of these states; empty: any).
// FullResults (include=result) returns every run's result files whole, as
// a run's own read does; a page is then at most MaxJobRunPageWithResults.
type AppJobRunQuery struct {
	Limit       int      `json:"limit"`
	Before      string   `json:"before"`
	Group       string   `json:"group"`
	States      []string `json:"states"`
	FullResults bool     `json:"full_results"`
}

// AppJobProgress is a run's (a rank's) latest progress as its job wrote it
// (docs/reference/app-format.md "Progress file"): Step, Total and
// ETASeconds null when it did not say; Message the job's text (empty
// strings when none); Metrics its latest values; UpdatedAt when the server
// took it.
type AppJobProgress struct {
	Step       *int64               `json:"step"`
	Total      *int64               `json:"total"`
	ETASeconds *int64               `json:"eta_seconds"`
	Message    AppText              `json:"message"`
	Metrics    []AppJobResultMetric `json:"metrics"`
	UpdatedAt  time.Time            `json:"updated_at"`
}

// AppJobRunModel is a model a run's model parameter named: the parameter,
// the model's ID and its name when the run was created.
type AppJobRunModel struct {
	Param string `json:"param"`
	ID    uint   `json:"id"`
	Name  string `json:"name"`
}

// AppJobModelParam is one model parameter of a job, for the form: its
// name, whether it is required, its title, and the models with files ready
// somewhere (at most MaxJobModelOptions, by name). A node that cannot read
// the model chosen for it is ineligible (reason "model").
type AppJobModelParam struct {
	Param    string           `json:"param"`
	Required bool             `json:"required"`
	Title    AppText          `json:"title"`
	Models   []AppJobModelRef `json:"models"`
}

// AppJobModelRef is a platform model a form offers: its ID, name and the
// source ID it was registered with (e.g. Qwen/Qwen3-0.6B; "" when none), by
// which an app finds the model its template is based on.
type AppJobModelRef struct {
	ID       uint   `json:"id"`
	Name     string `json:"name"`
	SourceID string `json:"source_id"`
}

// AppJobWaitLimits are the bounds of a run's wait: the longest wait, the
// wait a form starts with, how many runs may wait per instance and on the
// platform, and how many wait now on each.
type AppJobWaitLimits struct {
	MaxTimeoutSeconds     int `json:"max_timeout_seconds"`
	DefaultTimeoutSeconds int `json:"default_timeout_seconds"`
	MaxPerInstance        int `json:"max_per_instance"`
	MaxPlatform           int `json:"max_platform"`
	WaitingInstance       int `json:"waiting_instance"`
	WaitingPlatform       int `json:"waiting_platform"`
	// Full are the caps reached now (instance, platform; [] when a run may
	// wait): a run started with a wait would be refused APP_JOB_WAIT_LIMIT.
	Full []string `json:"full"`
}

// AppJobRankPlacement is where one rank of a run goes: its node and the
// idle cards of that node it holds, named or by rule.
type AppJobRankPlacement struct {
	NodeUUID   string         `json:"node_uuid"`
	GPUIndexes []int          `json:"gpu_indexes"`
	GPUs       *AppJobGPURule `json:"gpus,omitempty"`
}

// AppJobGPURule picks a run's (a rank's) cards from its node's idle ones the
// job can use, inside the transaction that claims them: Rule "all_idle"
// takes every one (at least the job's gpus.min), "count" the Count
// lowest-index ones. A run over several nodes whose ranks resolve to
// different counts is refused, unless Equalize (all_idle only) trims every
// rank to the smallest count.
type AppJobGPURule struct {
	Rule     string `json:"rule"`
	Count    int    `json:"count,omitempty"`
	Equalize bool   `json:"equalize,omitempty"`
}

// AppJobRunFailure is how a run (or one rank of it) failed: a stable code
// (APP_JOB_EXITED, APP_IMAGE_PULL_FAILED, ...), the values its text is
// built from (exit_code, node; for a run over several nodes also rank, the
// rank whose failure failed it) and the English detail, a fallback only.
type AppJobRunFailure struct {
	Code    string            `json:"code"`
	Params  map[string]string `json:"params"`
	Message string            `json:"message"`
}

// AppJobRun is one run. State is pending (not yet taken up by its node),
// pulling, running, canceling (a cancel is being carried out), succeeded,
// failed or canceled; the last three are final. ExitCode is the job's exit
// code, null until it exited; Failure is null unless the run failed.
// Progress is the image pull's, 0..1, while pulling. Params are the values
// it was given, defaults included; Image and ContentDigest (the sha256 of
// the app's compose file) say what ran. GPUIndexes are the cards it was
// given on its node. Cancelable and Deletable are what the server allows
// now. StartedAt is when its container was first seen running, FinishedAt
// when it ended; both null until then.
//
// Ranks are the run's ranks in rank order, one per node: a single-node run
// has one, rank 0, whose node, cards, state and exit code are the run's.
// For a run over several nodes NodeUUID, NodeName and GPUIndexes are rank
// 0's and GPUCount is what every rank holds; the run is pulling until every
// rank has started, running once all have, and it ends when every rank has
// ended: failed, naming the rank whose failure failed it and with its exit
// code, when one failed (the others are canceled).
type AppJobRun struct {
	ID            string            `json:"id"`
	InstanceID    string            `json:"instance_id"`
	App           string            `json:"app"`
	Job           string            `json:"job"`
	State         string            `json:"state"`
	ExitCode      *int              `json:"exit_code"`
	Failure       *AppJobRunFailure `json:"failure"`
	Progress      float64           `json:"progress"`
	NodeUUID      string            `json:"node_uuid"`
	NodeName      string            `json:"node_name"`
	GPUCount      int               `json:"gpu_count"`
	GPUIndexes    []int             `json:"gpu_indexes"`
	Params        map[string]string `json:"params"`
	Image         string            `json:"image"`
	ContentDigest string            `json:"content_digest"`
	Cancelable    bool              `json:"cancelable"`
	Deletable     bool              `json:"deletable"`
	CreatedAt     time.Time         `json:"created_at"`
	StartedAt     *time.Time        `json:"started_at"`
	FinishedAt    *time.Time        `json:"finished_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
	Ranks         []AppJobRunRank   `json:"ranks"`
	// ResultURL is the console address of the page that shows this run
	// (/apps/open/<instance>/<page>?<param>=<run id>) when its job names a
	// result_page the app still declares; "" otherwise.
	ResultURL string `json:"result_url"`
	// CreatedVia is how the run was created: "console" (the management
	// API) or "app" (its instance's app, through the platform API).
	// CreatedBy is the account that asked: the session's for the console,
	// the user an app forwarded the identity of; null when none is known.
	// Group is its run group ("" for none).
	CreatedVia string         `json:"created_via"`
	CreatedBy  *AppJobRunUser `json:"created_by"`
	Group      string         `json:"group"`
	// Result is what the job's result file reported: for a run on one
	// node, its file; for a run over several nodes, the worst verdict of
	// its ranks with rank 0's headline (each rank's file is under ranks[]).
	// Null when no rank wrote one that was taken. In a listing, checks are
	// [] and ranks[].result null: read the run for them.
	// ResultWarnings say which ranks wrote a file the platform did not take
	// (APP_JOB_RESULT_INVALID, with rank, reason and path).
	Result         *AppJobResult      `json:"result"`
	ResultWarnings []AppJobRunFailure `json:"result_warnings"`
	// WaitingSince is when a waiting run began to wait (its creation),
	// null unless its state is waiting; WaitDeadline when a run created
	// with a wait gives up (null for one created without); WaitReason why
	// a waiting run cannot claim its cards now (APP_JOB_CARD_BUSY with
	// node, gpu_index, reason - queued: an earlier waiting run wants it -
	// and rank; APP_JOB_CARDS_SHORT with node, want, idle; null when its
	// turn comes with the next pass, and for a run not waiting).
	WaitingSince *time.Time        `json:"waiting_since"`
	WaitDeadline *time.Time        `json:"wait_deadline"`
	WaitReason   *AppJobRunFailure `json:"wait_reason"`
	// ProgressDetail is rank 0's latest progress (each rank's is under
	// ranks[]), null while its job wrote none; Progress stays the image
	// pull's.
	ProgressDetail *AppJobProgress `json:"progress_detail"`
	// CancelGraceSeconds is the time between SIGTERM and SIGKILL when the
	// run is canceled.
	CancelGraceSeconds int `json:"cancel_grace_seconds"`
	// Models are the models its model parameters named ([] for none).
	Models []AppJobRunModel `json:"models"`
}

// AppJobRunUser is the account a run was created for.
type AppJobRunUser struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
}

// AppJobResult is a result file as the platform took it (docs/reference/
// app-format.md "Result file"): Verdict is pass, warn or fail; Consistent
// says it agrees with the exit code (a fail verdict from a job that exited
// 0, or a pass or warn from one that did not, is not: the exit code stays
// the run's verdict); Headline is the run's one figure, null when none.
type AppJobResult struct {
	Verdict    string                `json:"verdict"`
	Consistent bool                  `json:"consistent"`
	Headline   *AppJobResultHeadline `json:"headline"`
	Checks     []AppJobResultCheck   `json:"checks"`
}

// AppJobResultHeadline is a result's one figure.
type AppJobResultHeadline struct {
	Label AppText `json:"label"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

// AppJobResultCheck is one finding: Status is pass, warn, fail, skip or
// na; Entity what it is about (null when it names nothing), a card by its
// host device index; Code and Params a stable code the app defines and its
// values ("" and {} when none); Metrics what it measured; Title its text
// (empty strings when none).
type AppJobResultCheck struct {
	ID      string               `json:"id"`
	Status  string               `json:"status"`
	Entity  *AppJobResultEntity  `json:"entity"`
	Code    string               `json:"code"`
	Params  map[string]string    `json:"params"`
	Metrics []AppJobResultMetric `json:"metrics"`
	Title   AppText              `json:"title"`
}

// AppJobResultEntity is what a check is about: Kind node, gpu or link;
// GPUIndex the host device index of a card (null when it names none).
type AppJobResultEntity struct {
	Kind     string `json:"kind"`
	GPUIndex *int   `json:"gpu_index"`
}

// AppJobResultMetric is one measured value.
type AppJobResultMetric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

// AppJobRunGroup summarizes a run group of an instance: how many runs it
// has (Total), how many in each state (Counts, by state name; only states
// with runs), how many have not ended (Active), when the first and the
// last were created and when the last one finished (null while none has).
type AppJobRunGroup struct {
	Group          string         `json:"group"`
	InstanceID     string         `json:"instance_id"`
	Total          int            `json:"total"`
	Active         int            `json:"active"`
	Counts         map[string]int `json:"counts"`
	FirstCreatedAt time.Time      `json:"first_created_at"`
	LastCreatedAt  time.Time      `json:"last_created_at"`
	LastFinishedAt *time.Time     `json:"last_finished_at"`
	// Verdict is the worst result verdict of the group's ended runs (pass,
	// warn, fail; "" when none reported a result), Verdicts how many ended
	// runs reported each ({} for none).
	Verdict  string         `json:"verdict"`
	Verdicts map[string]int `json:"verdicts"`
	// Marker changes whenever the summary does (an opaque string): the
	// platform API's long poll (?since=<marker>&wait_seconds=N) answers
	// once it differs.
	Marker string `json:"marker"`
}

// AppJobRunGroupCancel is a group cancel's outcome: the runs it asked to
// end (Canceled, by ID; [] when every run had ended) and the group after.
type AppJobRunGroupCancel struct {
	Canceled []string       `json:"canceled"`
	Group    AppJobRunGroup `json:"group"`
}

// AppNodeJobResults is the node read model of job results
// (GET /nodes/{uuid}/job-results): for each card of the node, the checks
// about it of the newest run that reported any, across apps.
type AppNodeJobResults struct {
	NodeUUID string                `json:"node_uuid"`
	GPUs     []AppNodeGPUJobResult `json:"gpus"`
}

// AppNodeGPUJobResult is one card's latest checks: the run that reported
// them, its instance, app and job, and when.
type AppNodeGPUJobResult struct {
	GPUIndex     int                 `json:"gpu_index"`
	RunID        string              `json:"run_id"`
	InstanceID   string              `json:"instance_id"`
	InstanceName string              `json:"instance_name"`
	App          string              `json:"app"`
	Job          string              `json:"job"`
	RecordedAt   time.Time           `json:"recorded_at"`
	Checks       []AppJobResultCheck `json:"checks"`
}

// AppJobRunListRequest is GET /api/v1/app-job-runs's query, decoded: each
// list (repeatable or comma-separated) left empty keeps every value; Node
// is a node UUID (runs with a rank there); Group a run group; Limit 1-200
// (default 50); Cursor a page's Next. FullResults (include=result) returns
// every run's result files whole; the page is then at most 50.
type AppJobRunListRequest struct {
	Apps        []string `json:"app"`
	Instances   []string `json:"instance"`
	Jobs        []string `json:"job"`
	States      []string `json:"state"`
	Node        string   `json:"node"`
	Group       string   `json:"group"`
	Limit       int      `json:"limit"`
	Cursor      string   `json:"cursor"`
	FullResults bool     `json:"full_results"`
}

// AppPlatformModel is a model an app instance registered through the
// platform API (POST ${GPUWORKS_PLATFORM_URL}/v1/models): its ID, name and
// source ID, the run that made it ("" for none), when it was registered,
// and the console addresses that show it (ConsolePath) and open the deploy
// form with it chosen (DeployPath).
type AppPlatformModel struct {
	ID          uint      `json:"id"`
	Name        string    `json:"name"`
	SourceID    string    `json:"source_id"`
	JobRunID    string    `json:"job_run_id"`
	CreatedAt   time.Time `json:"created_at"`
	ConsolePath string    `json:"console_path"`
	DeployPath  string    `json:"deploy_path"`
}

// AppPlatformModelRequest registers a directory of the calling instance's
// data as a platform model: Name the model's name; SourcePath the
// directory, relative to the instance's data directory (Base "instance",
// the default) or to the app's (Base "app"), staying inside it; JobRunID
// the instance's run that made it (optional); Description a note
// (optional, at most 512 bytes, shown as the model's README when it has
// none).
type AppPlatformModelRequest struct {
	Name        string `json:"name"`
	SourcePath  string `json:"source_path"`
	Base        string `json:"base,omitempty"`
	JobRunID    string `json:"job_run_id,omitempty"`
	Description string `json:"description,omitempty"`
}

// AppJobRunPage is one page of the cluster's job runs, newest first; Next
// is the cursor of the page after it, "" on the last.
type AppJobRunPage struct {
	Items []AppJobRun `json:"items"`
	Next  string      `json:"next"`
}

// AppJobRunRank is one rank of a run: its node and cards, its state
// (pending, pulling, ready: pulled and waiting for the other ranks,
// running, succeeded, failed or canceled), its exit code (null until its
// container exited) and its failure (null unless it failed).
type AppJobRunRank struct {
	Rank       int               `json:"rank"`
	NodeUUID   string            `json:"node_uuid"`
	NodeName   string            `json:"node_name"`
	GPUIndexes []int             `json:"gpu_indexes"`
	State      string            `json:"state"`
	ExitCode   *int              `json:"exit_code"`
	Failure    *AppJobRunFailure `json:"failure"`
	// Result is the rank's result file (null when it wrote none that was
	// taken, and in a listing).
	Result *AppJobResult `json:"result"`
	// ProgressDetail is the rank's latest progress, null while none.
	ProgressDetail *AppJobProgress `json:"progress_detail"`
}

// AppPlatformNode is a node an instance's jobs can run on at all, as the
// platform API lists it for an app (GET ${GPUWORKS_PLATFORM_URL}/v1/nodes):
// whether it is online, its cards' vendor ("" without cards), every card
// with whether it is idle now, and the network groups it is in (see
// AppJobOptions.NetworkGroups; [] when none).
type AppPlatformNode struct {
	NodeUUID          string           `json:"node_uuid"`
	NodeName          string           `json:"node_name"`
	Online            bool             `json:"online"`
	AcceleratorVendor string           `json:"accelerator_vendor"`
	GPUs              []AppPlatformGPU `json:"gpus"`
	NetworkGroups     []string         `json:"network_groups"`
}

// AppPlatformGPU is one card of a node: its device index, model, memory and
// whether a run may take it now.
type AppPlatformGPU struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	MemoryBytes int64  `json:"memory_bytes"`
	Idle        bool   `json:"idle"`
}

// ModelAppOrigin is the app instance that registered a model from its data
// through the platform API, and the job run that made it ("" for none). A
// model no app registered has none (Model.App is absent).
type ModelAppOrigin struct {
	InstanceID string `json:"instance_id"`
	JobRunID   string `json:"job_run_id"`
}
