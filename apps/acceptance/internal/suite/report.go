package suite

import (
	"sort"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
)

// Report is a suite as people read it: the matrix of nodes by steps, the
// failures, and counts. It is derived from the state on every read; the
// JSON export and the API return it with the state.
type Report struct {
	Suite   State          `json:"suite"`
	Status  string         `json:"status"`
	Columns []Column       `json:"columns"`
	Rows    []Row          `json:"rows"`
	Punch   []PunchItem    `json:"failures"`
	Counts  map[string]int `json:"counts"`
}

// Column is one step of the matrix.
type Column struct {
	Step  string           `json:"step"`
	Test  string           `json:"test"`
	Scope Scope            `json:"scope"`
	Title platformapi.Text `json:"title"`
}

// Row is one node of the matrix.
type Row struct {
	Node  Target       `json:"node"`
	Cells []MatrixCell `json:"cells"`
}

// MatrixCell is a step on a node: Status is an outcome when the step is
// done there, else its phase (pending, starting, running).
type MatrixCell struct {
	Step         string                `json:"step"`
	Status       string                `json:"status"`
	RunID        string                `json:"run_id,omitempty"`
	Reason       string                `json:"reason,omitempty"`
	ReasonParams Params                `json:"reason_params,omitempty"`
	Headline     *platformapi.Headline `json:"headline,omitempty"`
	GPUIndexes   []int                 `json:"gpu_indexes,omitempty"`
	// Checks are the step's checks on this node (a cluster step: this
	// node's rank).
	Checks []platformapi.Check `json:"checks,omitempty"`
}

// PunchItem is one failure (or warning): where, what, measured against
// what threshold, and the run to look at.
type PunchItem struct {
	Node      Target           `json:"node"`
	Step      string           `json:"step"`
	Test      string           `json:"test"`
	Status    string           `json:"status"`
	GPU       *int             `json:"gpu,omitempty"`
	Check     string           `json:"check,omitempty"`
	Title     platformapi.Text `json:"title"`
	Measured  string           `json:"measured,omitempty"`
	Threshold string           `json:"threshold,omitempty"`
	Code      string           `json:"code,omitempty"`
	Message   string           `json:"message,omitempty"`
	RunID     string           `json:"run_id,omitempty"`
}

// ReasonNotParticipant marks a node a cluster step did not run over.
const ReasonNotParticipant = "NOT_A_PARTICIPANT"

// BuildReport derives the report of a suite; titles names each test (the
// catalog's titles; a test without one shows its name).
func BuildReport(s State, titles map[string]platformapi.Text) Report {
	r := Report{Suite: s, Status: s.Status(), Counts: map[string]int{}}
	for _, st := range s.Def.Steps {
		t, ok := titles[st.Test]
		if !ok {
			t = platformapi.Text{EN: st.Test, ZH: st.Test}
		}
		r.Columns = append(r.Columns, Column{Step: st.ID, Test: st.Test, Scope: st.Scope, Title: t})
	}
	for _, n := range s.Def.Nodes {
		row := Row{Node: n}
		for _, col := range r.Columns {
			mc := cellOn(s, col, n.UUID)
			row.Cells = append(row.Cells, mc)
			r.Counts[mc.Status]++
			r.Punch = append(r.Punch, punch(n, col, mc)...)
		}
		r.Rows = append(r.Rows, row)
	}
	return r
}

// cellOn is step col on node.
func cellOn(s State, col Column, node string) MatrixCell {
	if col.Scope == PerNode {
		c, _ := s.Cell(col.Step, node)
		mc := matrixCell(c)
		if c.Run != nil && c.Run.Result != nil {
			mc.Checks = c.Run.Result.Checks
			mc.Headline = c.Run.Result.Headline
		}
		return mc
	}
	c, _ := s.Cell(col.Step, "")
	mc := matrixCell(c)
	if c.Phase == PhaseDone && c.RunID == "" {
		return mc
	}
	in := false
	for _, n := range c.Nodes {
		in = in || n == node
	}
	if !in && c.Phase != PhasePending {
		return MatrixCell{Step: col.Step, Status: string(OutcomeSkip), Reason: ReasonNotParticipant}
	}
	if c.Run != nil {
		for _, rk := range c.Run.Ranks {
			if rk.NodeUUID != node {
				continue
			}
			mc.GPUIndexes = rk.GPUIndexes
			if rk.Result != nil {
				mc.Checks, mc.Headline = rk.Result.Checks, rk.Result.Headline
			}
			if rk.State == platformapi.StateFailed && mc.Status == string(OutcomePass) {
				mc.Status = string(OutcomeFail)
			}
		}
	}
	return mc
}

func matrixCell(c Cell) MatrixCell {
	mc := MatrixCell{Step: c.Step, Status: string(c.Phase), RunID: c.RunID, Reason: c.Reason, ReasonParams: c.ReasonParams, GPUIndexes: c.GPUIndexes}
	if c.Phase == PhaseDone {
		mc.Status = string(c.Outcome)
	}
	return mc
}

// punch lists what failed or warned in a cell: each failing or warning
// check, or the cell itself when it failed without one.
func punch(n Target, col Column, mc MatrixCell) []PunchItem {
	if mc.Status != string(OutcomeFail) && mc.Status != string(OutcomeError) && mc.Status != string(OutcomeWarn) {
		return nil
	}
	base := PunchItem{Node: n, Step: col.Step, Test: col.Test, RunID: mc.RunID}
	var out []PunchItem
	for _, c := range mc.Checks {
		if c.Status != "fail" && c.Status != "warn" {
			continue
		}
		it := base
		it.Status, it.Check, it.Title, it.Code = c.Status, c.ID, c.Title, c.Code
		if c.Entity != nil {
			it.GPU = c.Entity.GPUIndex
		}
		if len(c.Metrics) > 0 {
			it.Measured = kit.MetricText(c.Metrics[0].Value, c.Metrics[0].Unit)
		}
		if v, ok := c.Params["min"]; ok {
			it.Threshold = "≥ " + v
		}
		if v, ok := c.Params["max"]; ok {
			it.Threshold = "≤ " + v
		}
		it.Message = c.Params["message"]
		out = append(out, it)
	}
	if len(out) == 0 {
		it := base
		it.Status, it.Code = mc.Status, mc.Reason
		if code := mc.ReasonParams["code"]; code != "" {
			it.Message = code
		}
		out = append(out, it)
	}
	return out
}

// Summary is a suite in a list: its definition's essentials, status and
// counts of cells by status.
type Summary struct {
	ID         string         `json:"id"`
	Preset     string         `json:"preset"`
	CreatedAt  string         `json:"created_at"`
	CreatedBy  string         `json:"created_by,omitempty"`
	FinishedAt string         `json:"finished_at,omitempty"`
	Status     string         `json:"status"`
	Nodes      int            `json:"nodes"`
	Steps      int            `json:"steps"`
	Counts     map[string]int `json:"counts"`
}

// Summarize is the list entry of s.
func Summarize(s State) Summary {
	r := BuildReport(s, nil)
	out := Summary{ID: s.Def.ID, Preset: s.Def.Preset, CreatedAt: s.Def.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		CreatedBy: s.Def.CreatedBy, Status: r.Status, Nodes: len(s.Def.Nodes), Steps: len(s.Def.Steps), Counts: r.Counts}
	if s.FinishedAt != nil {
		out.FinishedAt = s.FinishedAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	return out
}

// GPUChecks groups a node's checks by GPU (host index), node-level checks
// under -1, sorted.
type GPUChecks struct {
	GPU    int         `json:"gpu"`
	Checks []StepCheck `json:"checks"`
}

// StepCheck is a check with the step it came from.
type StepCheck struct {
	Step  string            `json:"step"`
	RunID string            `json:"run_id,omitempty"`
	Check platformapi.Check `json:"check"`
}

// NodeChecks are the checks of every step on node, by GPU.
func NodeChecks(r Report, node string) []GPUChecks {
	by := map[int][]StepCheck{}
	for _, row := range r.Rows {
		if row.Node.UUID != node {
			continue
		}
		for _, mc := range row.Cells {
			for _, c := range mc.Checks {
				g := -1
				if c.Entity != nil && c.Entity.GPUIndex != nil {
					g = *c.Entity.GPUIndex
				}
				by[g] = append(by[g], StepCheck{Step: mc.Step, RunID: mc.RunID, Check: c})
			}
		}
	}
	var out []GPUChecks
	for g, cs := range by {
		out = append(out, GPUChecks{GPU: g, Checks: cs})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].GPU < out[b].GPU })
	return out
}
