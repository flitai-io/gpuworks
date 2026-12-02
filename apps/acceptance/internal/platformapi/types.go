// Package platformapi is the acceptance app's client of the platform API
// for apps (docs/reference/app-format.md "Platform API"): what the resident
// service calls at $GPUWORKS_PLATFORM_URL/v1/ to see the nodes its jobs can
// run on and to start, watch and cancel its own instance's job runs. The
// types below mirror the platform's wire JSON, only the fields the app
// reads; they are decoded leniently (unknown fields ignored) and encoded
// strictly (the platform refuses unknown request fields), and the tests
// hold them to literal wire JSON taken from the platform's own DTO tests.
// It imports nothing from the platform: an app is built apart from it.
package platformapi

import "time"

// Text is a string in the console's two languages.
type Text struct {
	EN string `json:"en"`
	ZH string `json:"zh"`
}

// Node is one node the instance's jobs can run on (GET /v1/nodes).
type Node struct {
	NodeUUID          string   `json:"node_uuid"`
	NodeName          string   `json:"node_name"`
	Online            bool     `json:"online"`
	AcceleratorVendor string   `json:"accelerator_vendor"`
	GPUs              []GPU    `json:"gpus"`
	NetworkGroups     []string `json:"network_groups"`
}

// IdleGPUs is the host indexes of the node's idle cards.
func (n Node) IdleGPUs() []int {
	var out []int
	for _, g := range n.GPUs {
		if g.Idle {
			out = append(out, g.Index)
		}
	}
	return out
}

// GPU is one card of a node.
type GPU struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	MemoryBytes int64  `json:"memory_bytes"`
	Idle        bool   `json:"idle"`
}

// GPU rules (the "rule" of a run's or rank's gpus).
const (
	RuleAllIdle = "all_idle"
	RuleCount   = "count"
)

// GPURule picks a run's (a rank's) cards when the platform claims them.
type GPURule struct {
	Rule     string `json:"rule"`
	Count    int    `json:"count,omitempty"`
	Equalize bool   `json:"equalize,omitempty"`
}

// RankPlacement is where one rank of a run over several nodes goes.
type RankPlacement struct {
	NodeUUID   string   `json:"node_uuid"`
	GPUIndexes []int    `json:"gpu_indexes,omitempty"`
	GPUs       *GPURule `json:"gpus,omitempty"`
}

// CreateRun is POST /v1/job-runs: Job on NodeUUID with GPUs (or no card
// for a job whose gpus.min is 0 when both are empty), or over Ranks; in
// Group.
type CreateRun struct {
	Job        string            `json:"job"`
	Params     map[string]string `json:"params,omitempty"`
	NodeUUID   string            `json:"node_uuid,omitempty"`
	GPUIndexes []int             `json:"gpu_indexes,omitempty"`
	GPUs       *GPURule          `json:"gpus,omitempty"`
	Ranks      []RankPlacement   `json:"ranks,omitempty"`
	Group      string            `json:"group,omitempty"`
}

// Run states; the last three are final.
const (
	StatePending   = "pending"
	StatePulling   = "pulling"
	StateRunning   = "running"
	StateCanceling = "canceling"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
	StateCanceled  = "canceled"
)

// Final reports whether a run in state has ended.
func Final(state string) bool {
	return state == StateSucceeded || state == StateFailed || state == StateCanceled
}

// Run is one job run as the platform reports it.
type Run struct {
	ID         string            `json:"id"`
	Job        string            `json:"job"`
	State      string            `json:"state"`
	ExitCode   *int              `json:"exit_code"`
	Failure    *Failure          `json:"failure"`
	NodeUUID   string            `json:"node_uuid"`
	NodeName   string            `json:"node_name"`
	GPUIndexes []int             `json:"gpu_indexes"`
	Params     map[string]string `json:"params"`
	CreatedAt  time.Time         `json:"created_at"`
	StartedAt  *time.Time        `json:"started_at"`
	FinishedAt *time.Time        `json:"finished_at"`
	Ranks      []Rank            `json:"ranks"`
	ResultURL  string            `json:"result_url"`
	Group      string            `json:"group"`
	// Result is null when no rank wrote a result file the platform took;
	// in a listing its checks are [] (read the run for them).
	Result *Result `json:"result"`
}

// NodeUUIDs are the nodes of the run's ranks, in rank order (the run's own
// node for a run without ranks).
func (r Run) NodeUUIDs() []string {
	if len(r.Ranks) == 0 {
		if r.NodeUUID == "" {
			return nil
		}
		return []string{r.NodeUUID}
	}
	out := make([]string, len(r.Ranks))
	for i, k := range r.Ranks {
		out[i] = k.NodeUUID
	}
	return out
}

// Rank is one rank of a run.
type Rank struct {
	Rank       int      `json:"rank"`
	NodeUUID   string   `json:"node_uuid"`
	NodeName   string   `json:"node_name"`
	GPUIndexes []int    `json:"gpu_indexes"`
	State      string   `json:"state"`
	ExitCode   *int     `json:"exit_code"`
	Failure    *Failure `json:"failure"`
	Result     *Result  `json:"result"`
}

// Failure is how a run (or rank) failed: a stable code and its values.
type Failure struct {
	Code    string            `json:"code"`
	Params  map[string]string `json:"params"`
	Message string            `json:"message"`
}

// Result is a job's result file as the platform took it.
type Result struct {
	Verdict    string    `json:"verdict"`
	Consistent bool      `json:"consistent"`
	Headline   *Headline `json:"headline"`
	Checks     []Check   `json:"checks"`
}

// Headline is a result's one figure.
type Headline struct {
	Label Text    `json:"label"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

// Check is one finding of a result.
type Check struct {
	ID      string            `json:"id"`
	Status  string            `json:"status"`
	Entity  *Entity           `json:"entity"`
	Code    string            `json:"code"`
	Params  map[string]string `json:"params"`
	Metrics []Metric          `json:"metrics"`
	Title   Text              `json:"title"`
}

// Entity is what a check is about; GPUIndex is a host index.
type Entity struct {
	Kind     string `json:"kind"`
	GPUIndex *int   `json:"gpu_index"`
}

// Metric is one measured value.
type Metric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

// Group summarizes a run group.
type Group struct {
	Group          string         `json:"group"`
	Total          int            `json:"total"`
	Active         int            `json:"active"`
	Counts         map[string]int `json:"counts"`
	LastCreatedAt  time.Time      `json:"last_created_at"`
	LastFinishedAt *time.Time     `json:"last_finished_at"`
}

// GroupCancel is a group cancel's outcome.
type GroupCancel struct {
	Canceled []string `json:"canceled"`
	Group    Group    `json:"group"`
}

// JobOptions is GET /v1/job-options?job=: the job as the console's form
// shows it (its parameters with their titles, defaults and bounds) and how
// a run of it is placed.
type JobOptions struct {
	Job          JobInfo `json:"job"`
	GPUsMin      int     `json:"gpus_min"`
	GPUsOptional bool    `json:"gpus_optional"`
	NodesMin     int     `json:"nodes_min"`
	NodesMax     int     `json:"nodes_max"`
}

// JobInfo is one job of the app.
type JobInfo struct {
	Name        string     `json:"name"`
	Title       Text       `json:"title"`
	Description Text       `json:"description"`
	GPUs        int        `json:"gpus"`
	GPUVendors  []string   `json:"gpu_vendors"`
	Privileged  bool       `json:"privileged"`
	Params      []JobParam `json:"params"`
}

// JobParam is one parameter of a job: Type is string, int, number, bool
// or enum; Default is nil when there is none.
type JobParam struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Default     *string  `json:"default"`
	Required    bool     `json:"required"`
	Title       Text     `json:"title"`
	Description Text     `json:"description"`
	Min         *float64 `json:"min"`
	Max         *float64 `json:"max"`
	Options     []string `json:"options"`
}
