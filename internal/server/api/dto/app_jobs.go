package dto

import "time"

// Job runs (docs/how-to/run-apps.md): one execution of an app's job, on
// cards the server gives it, against an app instance's data.

// AppJobOptions is what the form that starts a run needs, computed by the
// server (GET /app-instances/{id}/job-options?job=NAME): the job with its
// parameters, and the nodes that can hold the instance's data, each with its
// idle cards and, when it cannot take the run now, why not.
type AppJobOptions struct {
	Job   AppJob             `json:"job"`
	Nodes []AppJobNodeOption `json:"nodes"`
}

// AppJobNodeOption is one node a run of the job could use. Eligible says the
// run may be started there now; otherwise Reason says why not: "offline",
// "agent" (its agent runs no jobs), "storage" (the instance's storage is not
// ready there), "local" (the instance's data is on another node's local
// storage) or "cards" (fewer idle cards than the job needs). Cards are its
// idle cards ([] for none), the ones a run may be given.
type AppJobNodeOption struct {
	NodeUUID string       `json:"node_uuid"`
	NodeName string       `json:"node_name"`
	Eligible bool         `json:"eligible"`
	Reason   string       `json:"reason"`
	Cards    []AppJobCard `json:"cards"`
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
type AppJobRunCreateRequest struct {
	Job        string            `json:"job"`
	Params     map[string]string `json:"params"`
	NodeUUID   string            `json:"node_uuid"`
	GPUIndexes []int             `json:"gpu_indexes"`
}

// AppJobRunFailure is how a run failed: a stable code (APP_JOB_EXITED,
// APP_IMAGE_PULL_FAILED, ...), the values its text is built from
// (exit_code, node) and the English detail, a fallback only.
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
}
