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
// take such a run.
type AppJobOptions struct {
	Job           AppJob               `json:"job"`
	GPUsMin       int                  `json:"gpus_min"`
	GPUsOptional  bool                 `json:"gpus_optional"`
	NodesMin      int                  `json:"nodes_min"`
	NodesMax      int                  `json:"nodes_max"`
	NetworkGroups []AppJobNetworkGroup `json:"network_groups"`
	Nodes         []AppJobNodeOption   `json:"nodes"`
}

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
// storage) or "cards" (fewer idle cards than the job needs). Cards are its
// idle cards ([] for none), the ones a run may be given.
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
}

// AppJobCard is one card: its device index on the node, its model and its
// memory.
type AppJobCard struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	MemoryBytes int64  `json:"memory_bytes"`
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
type AppJobRunCreateRequest struct {
	Job        string                `json:"job"`
	Params     map[string]string     `json:"params"`
	NodeUUID   string                `json:"node_uuid"`
	GPUIndexes []int                 `json:"gpu_indexes"`
	Ranks      []AppJobRankPlacement `json:"ranks,omitempty"`
}

// AppJobRankPlacement is where one rank of a run goes: its node and the
// idle cards of that node it holds.
type AppJobRankPlacement struct {
	NodeUUID   string `json:"node_uuid"`
	GPUIndexes []int  `json:"gpu_indexes"`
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
}

// AppJobRunListRequest is GET /api/v1/app-job-runs's query, decoded: each
// list (repeatable or comma-separated) left empty keeps every value; Node
// is a node UUID (runs with a rank there); Group a run group; Limit 1-200
// (default 50); Cursor a page's Next.
type AppJobRunListRequest struct {
	Apps      []string `json:"app"`
	Instances []string `json:"instance"`
	Jobs      []string `json:"job"`
	States    []string `json:"state"`
	Node      string   `json:"node"`
	Group     string   `json:"group"`
	Limit     int      `json:"limit"`
	Cursor    string   `json:"cursor"`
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
}
