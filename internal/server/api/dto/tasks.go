package dto

import "time"

// The task center (docs/how-to/task-center.md, ADR 0148): one list of the
// work users submitted and the operations the platform runs, read from each
// owner's own rows. Nothing here is stored: a Task is a view of an owner's
// row, and every rule in it (its phase, its label, which actions it offers)
// is the owner's.

// Task categories: what users submitted, and what the platform runs.
const (
	TaskCategorySubmitted = "submitted"
	TaskCategorySystem    = "system"
)

// Task phases, the same four for every kind; the owner's own state is
// StateRaw.
const (
	TaskPhasePending  = "pending"
	TaskPhaseRunning  = "running"
	TaskPhaseStopping = "stopping"
	TaskPhaseEnded    = "ended"
)

// Task outcomes, set once a task ended.
const (
	TaskOutcomeSucceeded = "succeeded"
	TaskOutcomeFailed    = "failed"
	TaskOutcomeCanceled  = "canceled"
)

// Task actions: open its owner's page, cancel it, run it again, delete it.
// The owner decides which a row offers now.
const (
	TaskActionOpen   = "open"
	TaskActionCancel = "cancel"
	TaskActionRetry  = "retry"
	TaskActionDelete = "delete"
)

// LabelText is a label the server words in both console languages, for
// values the console has no dictionary of (a kind's name, an owner's state);
// the client picks the language.
type LabelText struct {
	EN string `json:"en"`
	ZH string `json:"zh"`
}

// TaskRef names a task's parent: the instance a job run belongs to, the
// deployment a benchmark run targets, the model a download fetches.
type TaskRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TaskFailure is how a task failed: a stable code, the values its text is
// built from, the English detail.
type TaskFailure struct {
	Code    string            `json:"code"`
	Params  map[string]string `json:"params"`
	Message string            `json:"message"`
}

// TaskProgress is how far a task got: Done of Total, counted in Unit
// (requests, bytes, nodes, points).
type TaskProgress struct {
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
	Unit  string `json:"unit"`
}

// TaskResultHeadline is the one figure a result leads with.
type TaskResultHeadline struct {
	Label LabelText `json:"label"`
	Value float64   `json:"value"`
	Unit  string    `json:"unit"`
}

// TaskResult is the verdict of a task that reports one (pass, warn, fail)
// and its headline figure.
type TaskResult struct {
	Verdict  string              `json:"verdict"`
	Headline *TaskResultHeadline `json:"headline"`
}

// TaskCard is a card a task holds or held.
type TaskCard struct {
	NodeUUID string `json:"node_uuid"`
	GPUIndex int    `json:"gpu_index"`
}

// TaskUser is who submitted a task.
type TaskUser struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
}

// Task is one row of the task center.
type Task struct {
	Kind      string    `json:"kind"`
	KindLabel LabelText `json:"kind_label"`
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	// Link is the console path of the owner's detail page.
	Link     string   `json:"link"`
	Parent   *TaskRef `json:"parent"`
	NodeUUID string   `json:"node_uuid"`
	NodeName string   `json:"node_name"`
	// Phase is one of the TaskPhase values; StateRaw and StateLabel are the
	// owner's own state.
	Phase      string        `json:"phase"`
	StateRaw   string        `json:"state_raw"`
	StateLabel LabelText     `json:"state_label"`
	Outcome    *string       `json:"outcome"`
	Failure    *TaskFailure  `json:"failure"`
	Progress   *TaskProgress `json:"progress"`
	Result     *TaskResult   `json:"result"`
	Cards      []TaskCard    `json:"cards"`
	CreatedBy  *TaskUser     `json:"created_by"`
	// Group is the run group of a job run ("" for none and for every other
	// kind).
	Group     string     `json:"group"`
	CreatedAt time.Time  `json:"created_at"`
	StartedAt *time.Time `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at"`
	// Actions are what the caller may do with it now (TaskAction values).
	Actions []string `json:"actions"`
}

// TaskListRequest is GET /api/v1/tasks's query, decoded: category
// (submitted, the default, or system), kinds and phases (each repeatable or
// comma-separated), node (a UUID), q (text in the title), since (ended tasks
// created since then; seven days by default), limit (1-100, default 50) and
// cursor (a page's next).
type TaskListRequest struct {
	Category string     `json:"category"`
	Kinds    []string   `json:"kind"`
	Phases   []string   `json:"phase"`
	NodeUUID string     `json:"node"`
	Query    string     `json:"q"`
	Group    string     `json:"group"`
	Since    *time.Time `json:"since"`
	Limit    int        `json:"limit"`
	Cursor   string     `json:"cursor"`
}

// TaskKindInfo is one kind a category lists, for the filter.
type TaskKindInfo struct {
	Kind  string    `json:"kind"`
	Label LabelText `json:"label"`
}

// TaskPage is one page of GET /api/v1/tasks, newest first. Next is the
// cursor of the page after it, "" on the last page. Kinds are the kinds
// this category lists for the caller; Unavailable the kinds whose rows could
// not be read this time (the page is then incomplete).
type TaskPage struct {
	Items       []Task         `json:"items"`
	Next        string         `json:"next"`
	Kinds       []TaskKindInfo `json:"kinds"`
	Unavailable []string       `json:"unavailable"`
}

// NodeOccupant is one thing running on a node: an inference instance, an
// app instance (no card; its ports) or a job run (its cards).
type NodeOccupant struct {
	Kind       string     `json:"kind"`
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Link       string     `json:"link"`
	Parent     *TaskRef   `json:"parent"`
	Cards      []int      `json:"cards"`
	Ports      []int      `json:"ports"`
	State      string     `json:"state"`
	StateLabel LabelText  `json:"state_label"`
	StartedAt  *time.Time `json:"started_at"`
}

// NodeOccupants is GET /api/v1/nodes/{uuid}/occupants. Unavailable lists the
// kinds that could not be read this time.
type NodeOccupants struct {
	Items       []NodeOccupant `json:"items"`
	Unavailable []string       `json:"unavailable"`
}
