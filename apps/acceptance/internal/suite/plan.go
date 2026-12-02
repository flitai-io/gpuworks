package suite

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
)

// ActionKind is what the driver is asked to do.
type ActionKind string

// Actions.
const (
	// ActStart starts the run of a cell (POST job-runs) and reports back
	// with Started or StartFailed.
	ActStart ActionKind = "start"
	// ActFetch reads an ended run in full (GET job-runs/{id}) and reports
	// back with Recorded.
	ActFetch ActionKind = "fetch"
	// ActCancel cancels the suite's run group and reports back with
	// CancelDone.
	ActCancel ActionKind = "cancel"
)

// Action is one thing to do.
type Action struct {
	Kind ActionKind
	// Cell is the index of the cell to start.
	Cell    int
	Request platformapi.CreateRun
	// RunID is the run to read.
	RunID string
}

// Limits of the state machine.
const (
	// MaxActive bounds the suite's runs that have not ended, below the
	// platform's limit of 64 per instance.
	MaxActive = 48
	// MaxFetches bounds the runs read in full per round.
	MaxFetches = 16
	// MinClusterNodes is the fewest nodes a cluster step runs over.
	MinClusterNodes = 2
	// lostAfter is how long a started run may be missing from the group's
	// listing before its cell gives it up.
	lostAfter = 10 * time.Minute
	// Backoff of a start the platform refused as busy.
	backoffFirst = 15 * time.Second
	backoffMax   = 2 * time.Minute
)

// Advance is one round of the state machine: it takes the suite's state,
// the runs the platform lists for its group and the time, and returns the
// new state and what to do next. It is pure: s is not changed.
func Advance(s State, runs []platformapi.Run, now time.Time) (State, []Action) {
	s = s.Clone()
	byID := make(map[string]platformapi.Run, len(runs))
	for _, r := range runs {
		byID[r.ID] = r
	}
	s.adopt(runs)
	// The driver performs a round's starts before the next round; a cell
	// still starting without a run lost its start (the resident stopped
	// while starting it, and no run of the group is its own) and is
	// started again.
	for i := range s.Cells {
		if s.Cells[i].Phase == PhaseStarting && s.Cells[i].RunID == "" {
			s.Cells[i].Phase = PhasePending
		}
	}

	var actions []Action
	fetches := 0
	for i := range s.Cells {
		c := &s.Cells[i]
		if c.RunID == "" || c.Phase == PhaseDone {
			continue
		}
		r, ok := byID[c.RunID]
		if !ok {
			if c.StartedAt != nil && now.Sub(*c.StartedAt) > lostAfter {
				s.finish(i, OutcomeError, ReasonRunLost, Params{"run": c.RunID}, now)
			}
			continue
		}
		c.Phase = PhaseRunning
		if len(r.GPUIndexes) > 0 {
			c.GPUIndexes = slices.Clone(r.GPUIndexes)
		}
		switch {
		case r.State == platformapi.StateCanceled:
			s = Recorded(s, r, now)
		case platformapi.Final(r.State) && fetches < MaxFetches:
			actions = append(actions, Action{Kind: ActFetch, RunID: r.ID})
			fetches++
		}
	}

	if s.CancelRequested != nil {
		if !s.CancelSent {
			actions = append(actions, Action{Kind: ActCancel})
		}
		for i, c := range s.Cells {
			if c.Phase == PhasePending || (c.Phase == PhaseStarting && c.RunID == "") {
				s.finish(i, OutcomeCancelled, ReasonCancelled, nil, now)
			}
		}
		s.markFinished(now)
		return s, actions
	}

	active := 0
	for _, c := range s.Cells {
		if c.Phase == PhaseRunning || c.Phase == PhaseStarting {
			active++
		}
	}
	for _, n := range s.Def.Nodes {
		for _, st := range s.Def.Steps {
			if st.Scope != PerNode {
				continue
			}
			_, i := s.Cell(st.ID, n.UUID)
			if i < 0 || s.Cells[i].Phase == PhaseDone {
				continue
			}
			if s.Cells[i].Phase != PhasePending {
				break
			}
			if s.gate(i, st, n, now) {
				continue
			}
			if !s.Cells[i].NextAttempt.IsZero() && now.Before(s.Cells[i].NextAttempt) || active >= MaxActive {
				break
			}
			if s.busyTimedOut(i, now) {
				continue
			}
			s.Cells[i].Phase = PhaseStarting
			actions = append(actions, Action{Kind: ActStart, Cell: i, Request: s.request(st, []string{n.UUID})})
			active++
			break
		}
	}

	if s.perNodeDone() {
		for _, st := range s.Def.Steps {
			if st.Scope != Cluster {
				continue
			}
			_, i := s.Cell(st.ID, "")
			if i < 0 || s.Cells[i].Phase == PhaseDone {
				continue
			}
			if s.Cells[i].Phase != PhasePending {
				break
			}
			nodes := s.participants(st)
			if len(nodes) < MinClusterNodes {
				s.finish(i, OutcomeSkip, ReasonTooFewNodes,
					Params{"nodes": strconv.Itoa(len(nodes)), "min": strconv.Itoa(MinClusterNodes)}, now)
				continue
			}
			if !s.Cells[i].NextAttempt.IsZero() && now.Before(s.Cells[i].NextAttempt) || active >= MaxActive {
				break
			}
			if s.busyTimedOut(i, now) {
				continue
			}
			s.Cells[i].Phase = PhaseStarting
			s.Cells[i].Nodes = nodes
			actions = append(actions, Action{Kind: ActStart, Cell: i, Request: s.request(st, nodes)})
			break
		}
	}
	s.markFinished(now)
	return s, actions
}

// adopt attaches to their cells the runs of the group no cell knows: a run
// the driver started but did not record before the resident stopped. A
// run belongs to the first cell without a run of the same test, node (or
// cluster) and parameters, oldest run first.
func (s *State) adopt(runs []platformapi.Run) {
	known := map[string]bool{}
	for _, c := range s.Cells {
		if c.RunID != "" {
			known[c.RunID] = true
		}
	}
	orphans := make([]platformapi.Run, 0, len(runs))
	for _, r := range runs {
		if !known[r.ID] {
			orphans = append(orphans, r)
		}
	}
	sort.SliceStable(orphans, func(a, b int) bool { return orphans[a].CreatedAt.Before(orphans[b].CreatedAt) })
	for _, r := range orphans {
		for i := range s.Cells {
			c := &s.Cells[i]
			if c.RunID != "" || (c.Phase != PhasePending && c.Phase != PhaseStarting) {
				continue
			}
			st, ok := s.Step(c.Step)
			if !ok || st.Test != r.Job || !sameParams(st.Params, r.Params) {
				continue
			}
			nodes := r.NodeUUIDs()
			if st.Scope == PerNode && (len(nodes) != 1 || nodes[0] != c.Node) || st.Scope == Cluster && len(nodes) < 2 {
				continue
			}
			c.RunID, c.Phase = r.ID, PhaseRunning
			created := r.CreatedAt
			c.StartedAt = &created
			if st.Scope == Cluster {
				c.Nodes = nodes
			}
			break
		}
	}
}

// sameParams reports whether a run was given the step's parameters (the
// run also lists the defaults of those the step left out).
func sameParams(step, run map[string]string) bool {
	for k, v := range step {
		if run[k] != v {
			return false
		}
	}
	return true
}

// gate finishes cell i as skipped when the step cannot run on node n: the
// node was stopped, a needed step did not pass, or its vendor does not
// run the job. It reports whether it did.
func (s *State) gate(i int, st Step, n Target, now time.Time) bool {
	if stopper := s.stoppedBy(n.UUID); stopper != "" {
		s.finish(i, OutcomeSkip, ReasonStopped, Params{"step": stopper}, now)
		return true
	}
	for _, need := range st.Needs {
		c, j := s.Cell(need, n.UUID)
		if j >= 0 && !(c.Phase == PhaseDone && c.Outcome.Passed()) {
			s.finish(i, OutcomeSkip, ReasonNeedsFailed, Params{"step": need}, now)
			return true
		}
	}
	if len(st.Vendors) > 0 && !slices.Contains(st.Vendors, n.Vendor) {
		s.finish(i, OutcomeSkip, ReasonVendor, Params{"vendor": n.Vendor}, now)
		return true
	}
	return false
}

// stoppedBy is the step whose failure stopped node, "" when none did.
func (s *State) stoppedBy(node string) string {
	for _, c := range s.Cells {
		if c.Node != node || c.Phase != PhaseDone || !c.Outcome.Failed() {
			continue
		}
		if st, ok := s.Step(c.Step); ok && st.StopNodeOnFail {
			return st.ID
		}
	}
	return ""
}

// participants are the nodes a cluster step runs over: those not stopped,
// of a vendor the job runs on, where every needed step passed.
func (s *State) participants(st Step) []string {
	var out []string
	for _, n := range s.Def.Nodes {
		if s.stoppedBy(n.UUID) != "" {
			continue
		}
		if len(st.Vendors) > 0 && !slices.Contains(st.Vendors, n.Vendor) {
			continue
		}
		ok := true
		for _, need := range st.Needs {
			c, j := s.Cell(need, n.UUID)
			if j >= 0 && !(c.Phase == PhaseDone && c.Outcome.Passed()) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, n.UUID)
		}
	}
	return out
}

// busyTimedOut finishes cell i as skipped when it has waited for busy
// cards longer than the suite allows.
func (s *State) busyTimedOut(i int, now time.Time) bool {
	c := s.Cells[i]
	wait := time.Duration(s.Def.BusyWaitSeconds) * time.Second
	if c.Attempts == 0 || c.WaitingSince.IsZero() || now.Sub(c.WaitingSince) < wait {
		return false
	}
	s.finish(i, OutcomeSkip, ReasonBusyTimeout, Params{"minutes": strconv.Itoa(int(wait / time.Minute)), "code": c.LastRefusal}, now)
	return true
}

func (s *State) perNodeDone() bool {
	for _, c := range s.Cells {
		if c.Node != "" && c.Phase != PhaseDone {
			return false
		}
	}
	return true
}

func (s *State) finish(i int, o Outcome, reason string, p Params, now time.Time) {
	c := &s.Cells[i]
	c.Phase, c.Outcome, c.Reason, c.ReasonParams = PhaseDone, o, reason, p
	t := now
	c.EndedAt = &t
}

func (s *State) markFinished(now time.Time) {
	if s.FinishedAt == nil && s.Finished() {
		t := now
		s.FinishedAt = &t
	}
}

// request is the run of step st on nodes: one node with all its idle cards
// (or none for a job whose cards are optional), or a rank on each node,
// every rank trimmed to the same count.
func (s *State) request(st Step, nodes []string) platformapi.CreateRun {
	req := platformapi.CreateRun{Job: st.Test, Params: st.Params, Group: s.Def.ID}
	if st.Scope == PerNode {
		req.NodeUUID = nodes[0]
		if !st.NoGPUs {
			req.GPUs = &platformapi.GPURule{Rule: platformapi.RuleAllIdle}
		}
		return req
	}
	for _, n := range nodes {
		p := platformapi.RankPlacement{NodeUUID: n}
		if !st.NoGPUs {
			p.GPUs = &platformapi.GPURule{Rule: platformapi.RuleAllIdle, Equalize: true}
		}
		req.Ranks = append(req.Ranks, p)
	}
	return req
}

// Started records that the run of cell i started as run. idle, when known,
// is each node's idle card count just before: a cluster run whose ranks
// hold fewer cards than a node had idle says so in the cell's note.
func Started(s State, i int, run platformapi.Run, idle map[string]int, now time.Time) State {
	s = s.Clone()
	c := &s.Cells[i]
	c.Phase, c.RunID, c.NextAttempt, c.LastRefusal = PhaseRunning, run.ID, time.Time{}, ""
	t := now
	c.StartedAt = &t
	c.GPUIndexes = slices.Clone(run.GPUIndexes)
	if c.Node == "" {
		c.Nodes = run.NodeUUIDs()
		c.Note = trimNote(s, run, idle)
	}
	return s
}

func trimNote(s State, run platformapi.Run, idle map[string]int) string {
	if len(run.Ranks) == 0 || idle == nil {
		return ""
	}
	held := len(run.Ranks[0].GPUIndexes)
	var trimmed []string
	for _, k := range run.Ranks {
		if n, ok := idle[k.NodeUUID]; ok && n > held {
			name := k.NodeName
			if t, ok := s.Target(k.NodeUUID); ok && name == "" {
				name = t.Name
			}
			trimmed = append(trimmed, fmt.Sprintf("%s %d→%d", name, n, held))
		}
	}
	if len(trimmed) == 0 {
		return ""
	}
	return "equalized: " + strings.Join(trimmed, ", ")
}

// StartFailed records that the platform did not start cell i: a busy card
// (or the instance's run budget, or the API's rate) and a transport or
// server failure are tried again after a backoff, up to the suite's busy
// wait; any other refusal ends the cell as an error.
func StartFailed(s State, i int, err error, now time.Time) State {
	s = s.Clone()
	c := &s.Cells[i]
	e, ok := platformapi.AsError(err)
	if ok && (e.Busy() || e.Transient()) {
		c.Phase = PhasePending
		c.Attempts++
		if c.WaitingSince.IsZero() {
			c.WaitingSince = now
		}
		delay := backoffFirst << min(c.Attempts-1, 4)
		delay = min(delay, backoffMax)
		if e.RetryAfter > delay {
			delay = e.RetryAfter
		}
		c.NextAttempt = now.Add(delay)
		c.LastRefusal = e.Code
		return s
	}
	p := Params{"code": "", "status": ""}
	if ok {
		p["code"], p["status"] = e.Code, strconv.Itoa(e.Status)
	} else {
		p["code"] = err.Error()
	}
	s.finish(i, OutcomeError, ReasonRefused, p, now)
	s.markFinished(now)
	return s
}

// Recorded records an ended run read in full: its cell is done with the
// outcome its state and result say.
func Recorded(s State, run platformapi.Run, now time.Time) State {
	s = s.Clone()
	for i := range s.Cells {
		c := &s.Cells[i]
		if c.RunID != run.ID {
			continue
		}
		r := run
		c.Run = &r
		if len(run.GPUIndexes) > 0 {
			c.GPUIndexes = slices.Clone(run.GPUIndexes)
		}
		o, reason, p := OutcomeOf(run)
		s.finish(i, o, reason, p, now)
		if run.FinishedAt != nil {
			t := *run.FinishedAt
			c.EndedAt = &t
		}
		break
	}
	s.markFinished(now)
	return s
}

// CancelDone records that the group cancel reached the platform.
func CancelDone(s State) State {
	s = s.Clone()
	s.CancelSent = true
	return s
}

// Cancel asks the suite to stop.
func Cancel(s State, now time.Time) State {
	s = s.Clone()
	if s.CancelRequested == nil && s.FinishedAt == nil {
		t := now
		s.CancelRequested = &t
	}
	return s
}

// OutcomeOf reads how an ended run went: a canceled run is cancelled; a
// run with a result is its verdict (fail when the verdict disagrees with
// a failed exit, skip when every check was skip or na); a run without one
// passed when it succeeded and erred otherwise.
func OutcomeOf(r platformapi.Run) (Outcome, string, Params) {
	if r.State == platformapi.StateCanceled {
		return OutcomeCancelled, "", nil
	}
	failed := r.State == platformapi.StateFailed
	if res := r.Result; res != nil {
		switch {
		case res.Verdict == "fail":
			return OutcomeFail, "", nil
		case failed:
			return OutcomeFail, ReasonInconsistent, nil
		case allNotApplicable(res.Checks):
			return OutcomeSkip, ReasonNotApplicable, Params{"code": res.Checks[0].Code}
		case res.Verdict == "warn":
			return OutcomeWarn, "", nil
		}
		return OutcomePass, "", nil
	}
	if failed {
		code := ""
		if r.Failure != nil {
			code = r.Failure.Code
		}
		return OutcomeError, ReasonRunFailed, Params{"code": code}
	}
	return OutcomePass, "", nil
}

func allNotApplicable(checks []platformapi.Check) bool {
	if len(checks) == 0 {
		return false
	}
	for _, c := range checks {
		if c.Status != "skip" && c.Status != "na" {
			return false
		}
	}
	return true
}
