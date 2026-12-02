package suite

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
)

var t0 = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

// def is a suite over nodes a, b and c (c an AMD node): burn (stops the
// node on failure), storage (no cards), nccl-single needing burn, and the
// cluster step nccl-multi needing burn and nccl-single, NVIDIA only.
func def() Definition {
	return Definition{
		ID: "acc-1", CreatedAt: t0, BusyWaitSeconds: 600,
		Nodes: []Target{{UUID: "a", Name: "node-a", Vendor: "nvidia"}, {UUID: "b", Name: "node-b", Vendor: "nvidia"}, {UUID: "c", Name: "node-c", Vendor: "amd"}},
		Steps: []Step{
			{ID: "burn", Test: "burn", Params: map[string]string{"DURATION": "60"}, Scope: PerNode, StopNodeOnFail: true},
			{ID: "storage", Test: "storage-fio", Scope: PerNode, NoGPUs: true},
			{ID: "nccl", Test: "nccl-single", Scope: PerNode, Needs: []string{"burn"}, Vendors: []string{"nvidia"}},
			{ID: "multi", Test: "nccl-multi", Scope: Cluster, Needs: []string{"burn", "nccl"}, Vendors: []string{"nvidia"}},
		},
	}
}

// platform is the runs of the group as the state machine sees them.
type platform struct {
	runs []platformapi.Run
	seq  int
}

func (p *platform) start(req platformapi.CreateRun, at time.Time) platformapi.Run {
	p.seq++
	r := platformapi.Run{ID: fmt.Sprintf("jobrun-%012d", p.seq), Job: req.Job, State: platformapi.StateRunning,
		NodeUUID: req.NodeUUID, Params: map[string]string{}, CreatedAt: at, Group: req.Group}
	for k, v := range req.Params {
		r.Params[k] = v
	}
	if req.GPUs != nil {
		r.GPUIndexes = []int{0, 1}
	}
	for i, rk := range req.Ranks {
		r.Ranks = append(r.Ranks, platformapi.Rank{Rank: i, NodeUUID: rk.NodeUUID, GPUIndexes: []int{0}})
	}
	if len(r.Ranks) > 0 {
		r.NodeUUID = r.Ranks[0].NodeUUID
	}
	p.runs = append(p.runs, r)
	return r
}

func (p *platform) end(id, state, verdict string) platformapi.Run {
	for i := range p.runs {
		if p.runs[i].ID == id {
			p.runs[i].State = state
			if verdict != "" {
				p.runs[i].Result = &platformapi.Result{Verdict: verdict, Consistent: true}
			}
			return p.runs[i]
		}
	}
	panic(id)
}

// round is one round of the driver (Driver.round): advance, perform the
// actions (starting what is asked, refusing with refuse when set, and
// recording what is asked to read), and advance again while reads ended
// cells, so a node moves on in the round its step ended.
func (p *platform) round(t *testing.T, s State, now time.Time, refuse error) (State, []Action) {
	t.Helper()
	var all []Action
	for pass := 0; pass < 3; pass++ {
		var acts []Action
		var fetched bool
		s, acts, fetched = p.pass(s, now, refuse)
		all = append(all, acts...)
		if !fetched {
			break
		}
	}
	return s, all
}

func (p *platform) pass(s State, now time.Time, refuse error) (State, []Action, bool) {
	s, acts := Advance(s, p.runs, now)
	fetched := false
	for _, a := range acts {
		switch a.Kind {
		case ActStart:
			if refuse != nil {
				s = StartFailed(s, a.Cell, refuse, now)
				continue
			}
			s = Started(s, a.Cell, p.start(a.Request, now), map[string]int{"a": 2, "b": 1}, now)
		case ActFetch:
			for _, r := range p.runs {
				if r.ID == a.RunID {
					s = Recorded(s, r, now)
					fetched = true
				}
			}
		case ActCancel:
			s = CancelDone(s)
		}
	}
	return s, acts, fetched
}

func cellOf(t *testing.T, s State, step, node string) Cell {
	t.Helper()
	c, i := s.Cell(step, node)
	if i < 0 {
		t.Fatalf("no cell %s/%s", step, node)
	}
	return c
}

func starts(acts []Action) []string {
	var out []string
	for _, a := range acts {
		if a.Kind == ActStart {
			n := a.Request.NodeUUID
			if len(a.Request.Ranks) > 0 {
				n = "cluster"
			}
			out = append(out, a.Request.Job+"@"+n)
		}
	}
	return out
}

// Per-node steps run in parallel across nodes and in order within a node;
// a node of a vendor a step does not run on skips it; the cluster step
// waits for every per-node cell and then runs over the nodes that passed.
func TestNodesRunInParallelAndStepsInOrder(t *testing.T) {
	p := &platform{}
	s := NewState(def())
	s, acts := p.round(t, s, t0, nil)
	if got := starts(acts); !slices.Equal(got, []string{"burn@a", "burn@b", "burn@c"}) {
		t.Fatalf("first round starts %v", got)
	}
	if req := acts[0].Request; req.GPUs == nil || req.GPUs.Rule != platformapi.RuleAllIdle || req.Group != "acc-1" || req.Params["DURATION"] != "60" {
		t.Fatalf("burn request %+v", req)
	}
	// Nothing more while the burns run.
	s, acts = p.round(t, s, t0.Add(time.Second), nil)
	if len(starts(acts)) != 0 {
		t.Fatalf("started %v while burns run", starts(acts))
	}
	// Burn ends on a: a moves on to storage, which takes no cards.
	p.end(cellOf(t, s, "burn", "a").RunID, platformapi.StateSucceeded, "pass")
	s, acts = p.round(t, s, t0.Add(2*time.Second), nil)
	if got := starts(acts); !slices.Equal(got, []string{"storage-fio@a"}) || acts[0].Request.GPUs != nil {
		t.Fatalf("after burn on a: %v %+v", got, acts)
	}
	if c := cellOf(t, s, "burn", "a"); c.Phase != PhaseDone || c.Outcome != OutcomePass || c.Run == nil {
		t.Fatalf("burn on a %+v", c)
	}
	// The rest: every per-node run passes.
	for round := 0; round < 10; round++ {
		for _, r := range p.runs {
			if !platformapi.Final(r.State) && r.Job != "nccl-multi" {
				p.end(r.ID, platformapi.StateSucceeded, "pass")
			}
		}
		s, acts = p.round(t, s, t0.Add(time.Duration(3+round)*time.Second), nil)
		if slices.Contains(starts(acts), "nccl-multi@cluster") {
			break
		}
	}
	if c := cellOf(t, s, "nccl", "c"); c.Outcome != OutcomeSkip || c.Reason != ReasonVendor || c.ReasonParams["vendor"] != "amd" {
		t.Fatalf("nccl on the AMD node %+v", c)
	}
	multi := cellOf(t, s, "multi", "")
	if multi.Phase != PhaseRunning || !slices.Equal(multi.Nodes, []string{"a", "b"}) {
		t.Fatalf("cluster cell %+v", multi)
	}
	// Node a had 2 idle cards and b 1: the ranks hold 1 each, which the
	// cell's note says.
	if multi.Note != "equalized: node-a 2→1" {
		t.Fatalf("note %q", multi.Note)
	}
	req := p.runs[len(p.runs)-1]
	if len(req.Ranks) != 2 {
		t.Fatalf("cluster run %+v", req)
	}
	p.end(multi.RunID, platformapi.StateSucceeded, "warn")
	s, _ = p.round(t, s, t0.Add(time.Minute), nil)
	if !s.Finished() || s.FinishedAt == nil || cellOf(t, s, "multi", "").Outcome != OutcomeWarn || s.Status() != "finished" {
		t.Fatalf("suite not finished: %+v", s)
	}
}

// A failed step with stop_node_on_fail skips the node's later steps and
// keeps it out of the cluster step, which then has too few nodes.
func TestStopOnFailAndClusterGating(t *testing.T) {
	p := &platform{}
	s := NewState(def())
	s, _ = p.round(t, s, t0, nil)
	p.end(cellOf(t, s, "burn", "a").RunID, platformapi.StateFailed, "fail")
	p.end(cellOf(t, s, "burn", "b").RunID, platformapi.StateSucceeded, "pass")
	p.end(cellOf(t, s, "burn", "c").RunID, platformapi.StateSucceeded, "pass")
	for i := 0; i < 8; i++ {
		s, _ = p.round(t, s, t0.Add(time.Duration(i+1)*time.Second), nil)
		for _, r := range p.runs {
			if !platformapi.Final(r.State) {
				p.end(r.ID, platformapi.StateSucceeded, "pass")
			}
		}
	}
	for _, step := range []string{"storage", "nccl"} {
		if c := cellOf(t, s, step, "a"); c.Outcome != OutcomeSkip || c.Reason != ReasonStopped || c.ReasonParams["step"] != "burn" || c.RunID != "" {
			t.Fatalf("%s on stopped node a: %+v", step, c)
		}
	}
	if c := cellOf(t, s, "burn", "a"); c.Outcome != OutcomeFail {
		t.Fatalf("burn on a %+v", c)
	}
	// b passed both needs; c is AMD: one node is too few.
	m := cellOf(t, s, "multi", "")
	if m.Outcome != OutcomeSkip || m.Reason != ReasonTooFewNodes || m.ReasonParams["nodes"] != "1" || m.RunID != "" {
		t.Fatalf("cluster cell %+v", m)
	}
	if !s.Finished() {
		t.Fatal("suite should be finished")
	}
}

// A step whose needed step did not pass on the node is skipped there, and
// the node is not a participant of the cluster step.
func TestNeedsGateANode(t *testing.T) {
	d := def()
	d.Steps[0].StopNodeOnFail = false
	p := &platform{}
	s := NewState(d)
	s, _ = p.round(t, s, t0, nil)
	p.end(cellOf(t, s, "burn", "a").RunID, platformapi.StateFailed, "")
	s, _ = p.round(t, s, t0.Add(time.Second), nil)
	if c := cellOf(t, s, "burn", "a"); c.Outcome != OutcomeError || c.Reason != ReasonRunFailed {
		t.Fatalf("burn without a result: %+v", c)
	}
	// storage still runs on a (no needs), then nccl is skipped.
	if c := cellOf(t, s, "storage", "a"); c.Phase != PhaseRunning {
		t.Fatalf("storage on a %+v", c)
	}
	p.end(cellOf(t, s, "storage", "a").RunID, platformapi.StateSucceeded, "pass")
	s, _ = p.round(t, s, t0.Add(2*time.Second), nil)
	if c := cellOf(t, s, "nccl", "a"); c.Outcome != OutcomeSkip || c.Reason != ReasonNeedsFailed || c.ReasonParams["step"] != "burn" {
		t.Fatalf("nccl on a %+v", c)
	}
	if got := s.participants(s.Def.Steps[3]); slices.Contains(got, "a") {
		t.Fatalf("participants %v include a", got)
	}
}

// Busy cards: the start is retried after a growing backoff (or the
// platform's Retry-After) until the suite's busy wait runs out, then the
// step is skipped and the node moves on. A refusal that is not about busy
// cards ends the cell as an error at once.
func TestBusyCardsRetryUntilTheDeadline(t *testing.T) {
	d := def()
	d.Nodes = d.Nodes[:1]
	d.BusyWaitSeconds = 120
	p := &platform{}
	s := NewState(d)
	busy := &platformapi.Error{Status: http.StatusConflict, Code: platformapi.CodeCardsShort}
	s, acts := p.round(t, s, t0, busy)
	c := cellOf(t, s, "burn", "a")
	if len(acts) != 1 || c.Phase != PhasePending || c.Attempts != 1 || !c.NextAttempt.Equal(t0.Add(15*time.Second)) || c.LastRefusal != platformapi.CodeCardsShort {
		t.Fatalf("after one busy refusal: %+v", c)
	}
	// Not before the backoff.
	if _, acts = p.round(t, s, t0.Add(10*time.Second), busy); len(starts(acts)) != 0 {
		t.Fatalf("retried before the backoff: %v", starts(acts))
	}
	s, _ = p.round(t, s, t0.Add(15*time.Second), busy)
	if c := cellOf(t, s, "burn", "a"); c.Attempts != 2 || !c.NextAttempt.Equal(t0.Add(45*time.Second)) {
		t.Fatalf("second backoff %+v", c)
	}
	// Retry-After longer than the backoff wins.
	s = StartFailed(s, 0, &platformapi.Error{Status: http.StatusTooManyRequests, Code: platformapi.CodeBusy, RetryAfter: time.Minute}, t0.Add(45*time.Second))
	if c := cellOf(t, s, "burn", "a"); !c.NextAttempt.Equal(t0.Add(105 * time.Second)) {
		t.Fatalf("retry-after %+v", c)
	}
	// Past the wait the step is skipped and the next one starts.
	s, acts = p.round(t, s, t0.Add(121*time.Second), nil)
	if c := cellOf(t, s, "burn", "a"); c.Outcome != OutcomeSkip || c.Reason != ReasonBusyTimeout || c.ReasonParams["minutes"] != "2" || c.ReasonParams["code"] != platformapi.CodeBusy {
		t.Fatalf("after the wait %+v", c)
	}
	if got := starts(acts); !slices.Equal(got, []string{"storage-fio@a"}) {
		t.Fatalf("next step %v", got)
	}
	// A refusal for another reason is an error with its code.
	s = StartFailed(s, 1, &platformapi.Error{Status: http.StatusUnprocessableEntity, Code: "APP_JOB_PARAMS_INVALID"}, t0.Add(122*time.Second))
	if c := cellOf(t, s, "storage", "a"); c.Outcome != OutcomeError || c.Reason != ReasonRefused || c.ReasonParams["code"] != "APP_JOB_PARAMS_INVALID" || c.ReasonParams["status"] != "422" {
		t.Fatalf("refused %+v", c)
	}
	// A transport failure is retried like a busy card.
	s = StartFailed(s, 2, &platformapi.Error{Code: platformapi.CodeTransportFailure}, t0.Add(123*time.Second))
	if c := cellOf(t, s, "nccl", "a"); c.Phase != PhasePending || c.Attempts != 1 {
		t.Fatalf("transport %+v", c)
	}
}

// Cancelling sends the group cancel once, ends every cell that has not
// started as cancelled, and waits for the running runs to end canceled.
func TestCancel(t *testing.T) {
	p := &platform{}
	s := NewState(def())
	s, _ = p.round(t, s, t0, nil)
	s = Cancel(s, t0.Add(time.Second))
	s, acts := p.round(t, s, t0.Add(time.Second), nil)
	if len(acts) != 1 || acts[0].Kind != ActCancel || !s.CancelSent {
		t.Fatalf("cancel actions %+v", acts)
	}
	if c := cellOf(t, s, "storage", "a"); c.Outcome != OutcomeCancelled || c.Reason != ReasonCancelled {
		t.Fatalf("not started %+v", c)
	}
	if s.Finished() || s.Status() != "cancelling" {
		t.Fatalf("finished before the runs ended: %s", s.Status())
	}
	_, acts = p.round(t, s, t0.Add(2*time.Second), nil)
	for _, a := range acts {
		if a.Kind == ActCancel || a.Kind == ActStart {
			t.Fatalf("again %+v", a)
		}
	}
	for _, n := range []string{"a", "b", "c"} {
		p.end(cellOf(t, s, "burn", n).RunID, platformapi.StateCanceled, "")
	}
	s, _ = p.round(t, s, t0.Add(3*time.Second), nil)
	if !s.Finished() || s.Status() != "cancelled" || cellOf(t, s, "burn", "a").Outcome != OutcomeCancelled {
		t.Fatalf("after the runs ended: %s %+v", s.Status(), s.Cells[0])
	}
	// Cancelling a finished suite changes nothing.
	if again := Cancel(s, t0.Add(time.Hour)); !again.CancelRequested.Equal(*s.CancelRequested) {
		t.Fatal("cancel moved")
	}
}

// A resident that stopped after the platform started a run but before it
// recorded it: the restarted state machine finds the run in the group and
// attaches it to its cell instead of starting another.
func TestResumeAdoptsRunsItDidNotRecord(t *testing.T) {
	p := &platform{}
	s := NewState(def())
	_, acts := Advance(s, nil, t0)
	// The driver started burn on a and b, then the resident stopped
	// before saving; the saved state still has the cells starting.
	saved, _ := Advance(s, nil, t0)
	p.start(acts[0].Request, t0)
	p.start(acts[1].Request, t0)
	// A run of another test on a is not adopted by burn.
	p.start(platformapi.CreateRun{Job: "storage-fio", NodeUUID: "a", Group: "acc-1"}, t0.Add(-time.Second))

	resumed, acts := p.round(t, saved, t0.Add(time.Minute), nil)
	if got := starts(acts); !slices.Equal(got, []string{"burn@c"}) {
		t.Fatalf("resumed starts %v, want only the run that never started", got)
	}
	if a, b := cellOf(t, resumed, "burn", "a"), cellOf(t, resumed, "burn", "b"); a.RunID != p.runs[0].ID || b.RunID != p.runs[1].ID || a.Phase != PhaseRunning {
		t.Fatalf("adopted %+v %+v", a, b)
	}
	// The storage run started before burn was not taken by the storage
	// cell either: storage only runs after burn on a, and adoption
	// attaches it to the pending storage cell all the same (same test,
	// node and parameters), so it is not started twice.
	if c := cellOf(t, resumed, "storage", "a"); c.RunID != p.runs[2].ID {
		t.Fatalf("storage %+v", c)
	}
	// A run whose parameters differ is not this step's.
	other := NewState(def())
	runs := []platformapi.Run{{ID: "jobrun-00000000aaaa", Job: "burn", NodeUUID: "a", Params: map[string]string{"DURATION": "600"}, State: platformapi.StateRunning}}
	other, _ = Advance(other, runs, t0)
	if c := cellOf(t, other, "burn", "a"); c.RunID == "jobrun-00000000aaaa" {
		t.Fatal("adopted a run with other parameters")
	}
}

// A run missing from the group for long is given up; one only briefly
// missing is waited for.
func TestLostRun(t *testing.T) {
	d := def()
	d.Nodes = d.Nodes[:1]
	p := &platform{}
	s := NewState(d)
	s, _ = p.round(t, s, t0, nil)
	gone := &platform{}
	s, _ = gone.round(t, s, t0.Add(time.Minute), nil)
	if c := cellOf(t, s, "burn", "a"); c.Phase != PhaseRunning {
		t.Fatalf("briefly missing %+v", c)
	}
	s, _ = gone.round(t, s, t0.Add(11*time.Minute), nil)
	if c := cellOf(t, s, "burn", "a"); c.Outcome != OutcomeError || c.Reason != ReasonRunLost {
		t.Fatalf("lost %+v", c)
	}
}

// The state machine never has more than MaxActive runs going.
func TestActiveRunsAreBounded(t *testing.T) {
	d := Definition{ID: "big", BusyWaitSeconds: 60, Steps: []Step{{ID: "burn", Test: "burn", Scope: PerNode}}}
	for i := 0; i < MaxActive+10; i++ {
		d.Nodes = append(d.Nodes, Target{UUID: fmt.Sprintf("n%03d", i), Vendor: "nvidia"})
	}
	_, acts := Advance(NewState(d), nil, t0)
	if len(acts) != MaxActive {
		t.Fatalf("%d starts, want %d", len(acts), MaxActive)
	}
}

func TestOutcomeOf(t *testing.T) {
	na := []platformapi.Check{{ID: "x", Status: "na", Code: "NO_RDMA_DEVICE"}}
	for _, tc := range []struct {
		run    platformapi.Run
		want   Outcome
		reason string
	}{
		{platformapi.Run{State: "succeeded"}, OutcomePass, ""},
		{platformapi.Run{State: "succeeded", Result: &platformapi.Result{Verdict: "warn"}}, OutcomeWarn, ""},
		{platformapi.Run{State: "failed", Result: &platformapi.Result{Verdict: "fail"}}, OutcomeFail, ""},
		{platformapi.Run{State: "succeeded", Result: &platformapi.Result{Verdict: "fail"}}, OutcomeFail, ""},
		{platformapi.Run{State: "failed", Result: &platformapi.Result{Verdict: "pass"}}, OutcomeFail, ReasonInconsistent},
		{platformapi.Run{State: "succeeded", Result: &platformapi.Result{Verdict: "pass", Checks: na}}, OutcomeSkip, ReasonNotApplicable},
		{platformapi.Run{State: "failed", Failure: &platformapi.Failure{Code: "APP_IMAGE_PULL_FAILED"}}, OutcomeError, ReasonRunFailed},
		{platformapi.Run{State: "canceled"}, OutcomeCancelled, ""},
	} {
		got, reason, _ := OutcomeOf(tc.run)
		if got != tc.want || reason != tc.reason {
			t.Errorf("%+v: %s %s, want %s %s", tc.run, got, reason, tc.want, tc.reason)
		}
	}
}
