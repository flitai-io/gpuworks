// Package fakeplatform is a stand-in for the platform API for apps
// (internal/server/appplatform) in the acceptance app's tests: the same
// routes, bearer token, error body ({error, code, params}), status codes
// and run shapes (taken from the platform's own DTO wire tests), with
// nodes and cards held in memory and runs that end when a test says so.
// It claims cards like the platform: a run takes idle cards by rule and a
// card that is not idle is refused with 409 APP_JOB_CARDS_SHORT.
package fakeplatform

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
)

// Token is the bearer token the fake accepts.
const Token = "gwplat_test"

// Platform is the fake.
type Platform struct {
	mu    sync.Mutex
	nodes []platformapi.Node
	runs  []*platformapi.Run
	jobs  map[string]platformapi.JobOptions
	seq   int
	now   func() time.Time
	// Calls counts requests by "METHOD route".
	Calls map[string]int
	// OnBehalf are the X-GPUWorks-On-Behalf-Of values runs were started
	// with, in order.
	OnBehalf []string
	// OnStart, when set, is told of each run started.
	OnStart func(r platformapi.Run)
}

// New makes a fake with nodes and the jobs' form dictionaries.
func New(nodes []platformapi.Node, jobs []platformapi.JobOptions) *Platform {
	p := &Platform{nodes: nodes, jobs: map[string]platformapi.JobOptions{}, now: time.Now, Calls: map[string]int{}}
	for _, j := range jobs {
		p.jobs[j.Job.Name] = j
	}
	return p
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": msg, "code": code, "params": map[string]any{}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ServeHTTP serves /platform/v1/....
func (p *Platform) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+Token {
		writeErr(w, http.StatusUnauthorized, "APP_PLATFORM_TOKEN_INVALID", "missing or invalid platform token")
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/platform/v1/")
	if !ok {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "no route")
		return
	}
	parts := strings.Split(path, "/")
	p.mu.Lock()
	defer p.mu.Unlock()
	route := r.Method + " " + parts[0]
	if len(parts) > 2 {
		route += "/" + parts[2]
	}
	p.Calls[route]++
	switch {
	case r.Method == http.MethodGet && path == "nodes":
		writeJSON(w, 200, map[string]any{"items": p.nodes, "total": len(p.nodes)})
	case r.Method == http.MethodGet && path == "job-options":
		o, ok := p.jobs[r.URL.Query().Get("job")]
		if !ok {
			writeErr(w, 404, "APP_JOB_NOT_FOUND", "no job")
			return
		}
		writeJSON(w, 200, o)
	case r.Method == http.MethodPost && path == "job-runs":
		p.create(w, r)
	case r.Method == http.MethodGet && path == "job-runs":
		p.list(w, r)
	case r.Method == http.MethodGet && len(parts) == 2 && parts[0] == "job-runs":
		run := p.find(parts[1])
		if run == nil {
			writeErr(w, 404, platformapi.CodeRunNotFound, "no job run")
			return
		}
		writeJSON(w, 200, run)
	case r.Method == http.MethodGet && len(parts) == 2 && parts[0] == "job-run-groups":
		g, ok := p.group(parts[1])
		if !ok {
			writeErr(w, 404, platformapi.CodeGroupNotFound, "no run in group")
			return
		}
		writeJSON(w, 200, g)
	case r.Method == http.MethodPost && len(parts) == 3 && parts[0] == "job-run-groups" && parts[2] == "cancel":
		g, ok := p.group(parts[1])
		if !ok {
			writeErr(w, 404, platformapi.CodeGroupNotFound, "no run in group")
			return
		}
		canceled := []string{}
		for _, run := range p.runs {
			if run.Group == parts[1] && !platformapi.Final(run.State) {
				p.endLocked(run, platformapi.StateCanceled, nil, nil)
				canceled = append(canceled, run.ID)
			}
		}
		g, _ = p.group(parts[1])
		writeJSON(w, 200, platformapi.GroupCancel{Canceled: canceled, Group: g})
	default:
		writeErr(w, 404, "NOT_FOUND", "no platform API route "+r.Method+" "+r.URL.Path)
	}
}

func (p *Platform) find(id string) *platformapi.Run {
	for _, r := range p.runs {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (p *Platform) node(uuid string) *platformapi.Node {
	for i := range p.nodes {
		if p.nodes[i].NodeUUID == uuid {
			return &p.nodes[i]
		}
	}
	return nil
}

// claim takes the idle cards of node by rule; ok false when too few.
func (p *Platform) claim(uuid string, rule *platformapi.GPURule, min int, take int) ([]int, bool) {
	n := p.node(uuid)
	if n == nil {
		return nil, false
	}
	idle := n.IdleGPUs()
	want := len(idle)
	if rule != nil && rule.Rule == platformapi.RuleCount {
		want = rule.Count
	}
	if take > 0 {
		want = take
	}
	if rule == nil {
		want = 0
	}
	if len(idle) < max(want, min) || (rule != nil && want == 0) {
		return nil, false
	}
	got := idle[:want]
	for i := range n.GPUs {
		if slices.Contains(got, n.GPUs[i].Index) {
			n.GPUs[i].Idle = false
		}
	}
	return slices.Clone(got), true
}

func (p *Platform) create(w http.ResponseWriter, r *http.Request) {
	var req platformapi.CreateRun
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeErr(w, 400, "BAD_REQUEST", "the request body is not a job run request")
		return
	}
	opts, ok := p.jobs[req.Job]
	if !ok {
		writeErr(w, 404, "APP_JOB_NOT_FOUND", "no job "+req.Job)
		return
	}
	if v := r.Header.Get(platformapi.OnBehalfOfHeader); v != "" {
		if v == "expired" {
			writeErr(w, 400, platformapi.CodeOnBehalfInvalid, "expired")
			return
		}
		p.OnBehalf = append(p.OnBehalf, v)
	} else {
		p.OnBehalf = append(p.OnBehalf, "")
	}
	params := map[string]string{}
	for _, jp := range opts.Job.Params {
		if jp.Default != nil {
			params[jp.Name] = *jp.Default
		}
	}
	for k, v := range req.Params {
		params[k] = v
	}
	p.seq++
	now := p.now().UTC()
	run := &platformapi.Run{ID: fmt.Sprintf("jobrun-%012x", p.seq), Job: req.Job, State: platformapi.StatePending,
		Params: params, CreatedAt: now, Group: req.Group, GPUIndexes: []int{}, Ranks: []platformapi.Rank{}}
	minCards := opts.GPUsMin
	if opts.GPUsOptional {
		minCards = 0
	}
	if len(req.Ranks) > 0 {
		counts := []int{}
		for _, rk := range req.Ranks {
			if n := p.node(rk.NodeUUID); n != nil {
				counts = append(counts, len(n.IdleGPUs()))
			}
		}
		take := 0
		if len(counts) > 0 && req.Ranks[0].GPUs != nil && req.Ranks[0].GPUs.Equalize {
			take = slices.Min(counts)
		}
		var claimed [][]int
		for _, rk := range req.Ranks {
			got, ok := p.claim(rk.NodeUUID, rk.GPUs, minCards, take)
			if !ok {
				p.release(req.Ranks, claimed)
				writeErr(w, 409, platformapi.CodeCardsShort, "node has too few idle cards")
				return
			}
			claimed = append(claimed, got)
		}
		for i, rk := range req.Ranks {
			run.Ranks = append(run.Ranks, platformapi.Rank{Rank: i, NodeUUID: rk.NodeUUID, NodeName: p.node(rk.NodeUUID).NodeName,
				GPUIndexes: claimed[i], State: platformapi.StatePending})
		}
		run.NodeUUID, run.NodeName, run.GPUIndexes = run.Ranks[0].NodeUUID, run.Ranks[0].NodeName, run.Ranks[0].GPUIndexes
	} else {
		n := p.node(req.NodeUUID)
		if n == nil {
			writeErr(w, 409, "APP_JOB_NODE_INELIGIBLE", "no node")
			return
		}
		got, ok := p.claim(req.NodeUUID, req.GPUs, minCards, 0)
		if !ok {
			writeErr(w, 409, platformapi.CodeCardsShort, "node has too few idle cards")
			return
		}
		run.NodeUUID, run.NodeName, run.GPUIndexes = n.NodeUUID, n.NodeName, got
		run.Ranks = []platformapi.Rank{{Rank: 0, NodeUUID: n.NodeUUID, NodeName: n.NodeName, GPUIndexes: got, State: platformapi.StatePending}}
	}
	p.runs = append(p.runs, run)
	if p.OnStart != nil {
		p.OnStart(*run)
	}
	writeJSON(w, http.StatusCreated, run)
}

func (p *Platform) release(ranks []platformapi.RankPlacement, claimed [][]int) {
	for i, got := range claimed {
		n := p.node(ranks[i].NodeUUID)
		for j := range n.GPUs {
			if slices.Contains(got, n.GPUs[j].Index) {
				n.GPUs[j].Idle = true
			}
		}
	}
}

// list answers a page newest first; checks are [] and ranks' results
// null, as the platform's listing has them.
func (p *Platform) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	if v := q.Get("limit"); v != "" {
		limit, _ = strconv.Atoi(v)
	}
	var out []platformapi.Run
	started := q.Get("before") == ""
	for i := len(p.runs) - 1; i >= 0; i-- {
		run := *p.runs[i]
		if !started {
			started = run.ID == q.Get("before")
			continue
		}
		if g := q.Get("group"); g != "" && run.Group != g {
			continue
		}
		if run.Result != nil {
			res := *run.Result
			res.Checks = []platformapi.Check{}
			run.Result = &res
		}
		ranks := make([]platformapi.Rank, len(run.Ranks))
		for j, rk := range run.Ranks {
			rk.Result = nil
			ranks[j] = rk
		}
		run.Ranks = ranks
		out = append(out, run)
		if len(out) == limit {
			break
		}
	}
	if out == nil {
		out = []platformapi.Run{}
	}
	writeJSON(w, 200, map[string]any{"items": out})
}

func (p *Platform) group(name string) (platformapi.Group, bool) {
	g := platformapi.Group{Group: name, Counts: map[string]int{}}
	for _, r := range p.runs {
		if r.Group != name {
			continue
		}
		g.Total++
		g.Counts[r.State]++
		if !platformapi.Final(r.State) {
			g.Active++
		}
		if r.CreatedAt.After(g.LastCreatedAt) {
			g.LastCreatedAt = r.CreatedAt
		}
		if r.FinishedAt != nil && (g.LastFinishedAt == nil || r.FinishedAt.After(*g.LastFinishedAt)) {
			t := *r.FinishedAt
			g.LastFinishedAt = &t
		}
	}
	return g, g.Total > 0
}

func (p *Platform) endLocked(run *platformapi.Run, state string, exit *int, res *platformapi.Result) {
	now := p.now().UTC()
	run.State, run.ExitCode, run.FinishedAt, run.Result = state, exit, &now, res
	if state == platformapi.StateFailed && res == nil {
		run.Failure = &platformapi.Failure{Code: "APP_JOB_EXITED", Params: map[string]string{"exit_code": "2"}}
	}
	for i := range run.Ranks {
		run.Ranks[i].State, run.Ranks[i].ExitCode, run.Ranks[i].Result = state, exit, res
		n := p.node(run.Ranks[i].NodeUUID)
		for j := range n.GPUs {
			if slices.Contains(run.Ranks[i].GPUIndexes, n.GPUs[j].Index) {
				n.GPUs[j].Idle = true
			}
		}
	}
}

// End ends run id with state and, when res is not nil, a result file.
func (p *Platform) End(id, state string, res *platformapi.Result) {
	p.mu.Lock()
	defer p.mu.Unlock()
	run := p.find(id)
	if run == nil {
		panic("no run " + id)
	}
	code := 0
	if state == platformapi.StateFailed {
		code = 1
	}
	p.endLocked(run, state, &code, res)
}

// SetRunning marks run id running.
func (p *Platform) SetRunning(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if run := p.find(id); run != nil && !platformapi.Final(run.State) {
		run.State = platformapi.StateRunning
	}
}

// Busy marks card index of node busy (another user's run) or idle.
func (p *Platform) Busy(node string, index int, busy bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := p.node(node)
	for i := range n.GPUs {
		if n.GPUs[i].Index == index {
			n.GPUs[i].Idle = !busy
		}
	}
}

// Runs is every run, oldest first.
func (p *Platform) Runs() []platformapi.Run {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]platformapi.Run, len(p.runs))
	for i, r := range p.runs {
		out[i] = *r
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].CreatedAt.Before(out[b].CreatedAt) })
	return out
}

// Active is the runs that have not ended.
func (p *Platform) Active() []platformapi.Run {
	var out []platformapi.Run
	for _, r := range p.Runs() {
		if !platformapi.Final(r.State) {
			out = append(out, r)
		}
	}
	return out
}
