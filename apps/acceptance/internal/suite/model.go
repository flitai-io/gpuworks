// Package suite runs acceptance suites: many tests over many nodes as one
// user action. A suite is a list of steps (each one of the app's jobs with
// its parameters and thresholds) over a set of target nodes, run through
// the platform API as one run group. Per-node steps run node by node in
// parallel across nodes and in order within a node (a node's cards are
// exclusive to one run at a time); cluster steps run afterwards over the
// nodes that passed what they need.
//
// The scheduling is a pure state machine (Advance, Started, StartFailed,
// Recorded): it takes the suite's state and the runs the platform reports
// for the group and returns the next actions; the Driver performs them and
// polls. The state is kept in the instance's data directory, so a resident
// that restarts resumes its suites from the group's runs, which are the
// truth about what ran.
package suite

import (
	"slices"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
)

// Scope is where a step runs.
type Scope string

// Scopes.
const (
	// PerNode steps run once on each target node.
	PerNode Scope = "per_node"
	// Cluster steps run once over the target nodes that passed their needs.
	Cluster Scope = "cluster"
)

// Definition is what a suite was asked to do; it does not change once the
// suite starts.
type Definition struct {
	// ID is the suite's ID and its run group on the platform.
	ID        string    `json:"id"`
	Preset    string    `json:"preset"`
	CreatedAt time.Time `json:"created_at"`
	// CreatedBy is the account that started it, as its identity named it.
	CreatedBy string   `json:"created_by,omitempty"`
	Nodes     []Target `json:"nodes"`
	Steps     []Step   `json:"steps"`
	// BusyWaitSeconds bounds how long a step waits for busy cards (the
	// platform refusing the run because a card is taken) before it is
	// skipped.
	BusyWaitSeconds int `json:"busy_wait_seconds"`
}

// Target is one node the suite runs on.
type Target struct {
	UUID   string `json:"uuid"`
	Name   string `json:"name"`
	Vendor string `json:"vendor"`
}

// Step is one test of the suite.
type Step struct {
	// ID names the step in the suite (the test's name unless the suite runs
	// one test twice).
	ID   string `json:"id"`
	Test string `json:"test"`
	// Params are the job's parameters; those left out take their defaults.
	Params map[string]string `json:"params"`
	Scope  Scope             `json:"scope"`
	// Needs are steps that must have passed (pass or warn) on a node for
	// this step to run there; a cluster step runs over the nodes that
	// passed all of them.
	Needs []string `json:"needs,omitempty"`
	// StopNodeOnFail skips a node's later steps (and keeps it out of
	// cluster steps) when this step fails or errs there.
	StopNodeOnFail bool `json:"stop_node_on_fail"`
	// NoGPUs is set for a job whose cards are optional (gpus.min 0): it is
	// started with none. Otherwise it takes every idle card of the node.
	NoGPUs bool `json:"no_gpus,omitempty"`
	// Vendors are the accelerator vendors the job runs on (empty: any);
	// a node of another vendor skips it.
	Vendors []string `json:"vendors,omitempty"`
}

// Phase is where a cell is in its life.
type Phase string

// Phases.
const (
	PhasePending  Phase = "pending"
	PhaseStarting Phase = "starting"
	PhaseRunning  Phase = "running"
	PhaseDone     Phase = "done"
)

// Outcome is how a cell ended.
type Outcome string

// Outcomes. Error is a run that could not be carried out (it failed
// without a verdict, or the platform refused it); Skip is a step that did
// not run on the node, or whose every check was not applicable there.
const (
	OutcomePass      Outcome = "pass"
	OutcomeWarn      Outcome = "warn"
	OutcomeFail      Outcome = "fail"
	OutcomeError     Outcome = "error"
	OutcomeSkip      Outcome = "skip"
	OutcomeCancelled Outcome = "cancelled"
)

// Passed reports whether o lets the steps that need it run.
func (o Outcome) Passed() bool { return o == OutcomePass || o == OutcomeWarn }

// Failed reports whether o stops a node whose step says StopNodeOnFail.
func (o Outcome) Failed() bool { return o == OutcomeFail || o == OutcomeError }

// Reason codes a cell can carry (with params), the suite's own.
const (
	ReasonStopped       = "NODE_STOPPED"         // {step}: an earlier step failed with stop_node_on_fail
	ReasonNeedsFailed   = "NEEDS_NOT_PASSED"     // {step}: a step this one needs did not pass
	ReasonVendor        = "VENDOR_UNSUPPORTED"   // {vendor}
	ReasonBusyTimeout   = "CARDS_BUSY_TIMEOUT"   // {minutes, code}: busy cards past the wait
	ReasonRefused       = "PLATFORM_REFUSED"     // {code, status}: the platform refused the run
	ReasonTooFewNodes   = "TOO_FEW_NODES"        // {nodes, min}: a cluster step without enough nodes
	ReasonCancelled     = "SUITE_CANCELLED"      // the suite was cancelled before the step ran
	ReasonRunFailed     = "RUN_FAILED"           // {code}: the run failed without a verdict
	ReasonNotApplicable = "NOT_APPLICABLE"       // {code}: every check was skip or na
	ReasonRunLost       = "RUN_LOST"             // {run}: the run is gone from the group
	ReasonInconsistent  = "VERDICT_INCONSISTENT" // the result's verdict disagrees with the exit code
)

// Cell is one step on one node (a per-node step), or one cluster step
// (Node empty).
type Cell struct {
	Step  string `json:"step"`
	Node  string `json:"node,omitempty"`
	Phase Phase  `json:"phase"`
	RunID string `json:"run_id,omitempty"`
	// Attempts counts the starts the platform refused as busy; NextAttempt
	// is when to try again and WaitingSince when the first was refused.
	Attempts     int        `json:"attempts,omitempty"`
	NextAttempt  time.Time  `json:"next_attempt,omitzero"`
	WaitingSince time.Time  `json:"waiting_since,omitzero"`
	LastRefusal  string     `json:"last_refusal,omitempty"`
	Outcome      Outcome    `json:"outcome,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	ReasonParams Params     `json:"reason_params,omitempty"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
	// Nodes are a cluster cell's participants, in rank order.
	Nodes []string `json:"nodes,omitempty"`
	// Note says what the suite did to fit the run (cards trimmed to the
	// smallest node of a cluster step).
	Note string `json:"note,omitempty"`
	// Run is the run as last read in full once it ended (with its
	// result's checks); nil before.
	Run *platformapi.Run `json:"run,omitempty"`
	// GPUIndexes are the cards the run held (rank 0's for a cluster run).
	GPUIndexes []int `json:"gpu_indexes,omitempty"`
}

// Params are a reason's values.
type Params map[string]string

// State is a suite: its definition and its cells.
type State struct {
	Def   Definition `json:"definition"`
	Cells []Cell     `json:"cells"`
	// CancelRequested is when someone cancelled the suite; CancelSent says
	// the group cancel reached the platform.
	CancelRequested *time.Time `json:"cancel_requested,omitempty"`
	CancelSent      bool       `json:"cancel_sent,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
}

// NewState lays out the cells of def, all pending: every per-node step on
// every node, in step order, then one cell per cluster step.
func NewState(def Definition) State {
	s := State{Def: def}
	for _, n := range def.Nodes {
		for _, st := range def.Steps {
			if st.Scope == PerNode {
				s.Cells = append(s.Cells, Cell{Step: st.ID, Node: n.UUID, Phase: PhasePending})
			}
		}
	}
	for _, st := range def.Steps {
		if st.Scope == Cluster {
			s.Cells = append(s.Cells, Cell{Step: st.ID, Phase: PhasePending})
		}
	}
	return s
}

// Clone is a deep copy, so a caller holding one never sees another's
// changes.
func (s State) Clone() State {
	out := s
	out.Cells = make([]Cell, len(s.Cells))
	for i, c := range s.Cells {
		c.Nodes = slices.Clone(c.Nodes)
		c.GPUIndexes = slices.Clone(c.GPUIndexes)
		if c.ReasonParams != nil {
			p := Params{}
			for k, v := range c.ReasonParams {
				p[k] = v
			}
			c.ReasonParams = p
		}
		out.Cells[i] = c
	}
	return out
}

// Finished reports whether every cell is done.
func (s State) Finished() bool {
	for _, c := range s.Cells {
		if c.Phase != PhaseDone {
			return false
		}
	}
	return true
}

// Step is the step named id.
func (s State) Step(id string) (Step, bool) {
	for _, st := range s.Def.Steps {
		if st.ID == id {
			return st, true
		}
	}
	return Step{}, false
}

// Target is the node uuid of the suite.
func (s State) Target(uuid string) (Target, bool) {
	for _, n := range s.Def.Nodes {
		if n.UUID == uuid {
			return n, true
		}
	}
	return Target{}, false
}

// Cell is the cell of step on node ("" for a cluster step) and its index.
func (s State) Cell(step, node string) (Cell, int) {
	for i, c := range s.Cells {
		if c.Step == step && c.Node == node {
			return c, i
		}
	}
	return Cell{}, -1
}

// Status is the suite's overall state for lists.
func (s State) Status() string {
	switch {
	case s.FinishedAt != nil && s.CancelRequested != nil:
		return "cancelled"
	case s.FinishedAt != nil:
		return "finished"
	case s.CancelRequested != nil:
		return "cancelling"
	}
	return "running"
}
