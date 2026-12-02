package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
)

// Platform is the part of the platform API a Manager uses
// (platformapi.Client).
type Platform interface {
	Nodes(ctx context.Context) ([]platformapi.Node, error)
	StartRun(ctx context.Context, req platformapi.CreateRun, onBehalfOf string) (platformapi.Run, error)
	GroupRuns(ctx context.Context, group string, maxPages int) ([]platformapi.Run, error)
	GetRun(ctx context.Context, id string) (platformapi.Run, error)
	Group(ctx context.Context, group string) (platformapi.Group, error)
	CancelGroup(ctx context.Context, group string) (platformapi.GroupCancel, error)
}

// Defaults of a Manager.
const (
	// DefaultPoll is how often a running suite polls its group: one
	// summary call per round, the listing only when the summary moved.
	DefaultPoll = 5 * time.Second
	// relistEvery lists the group even when its summary has not moved.
	relistEvery = time.Minute
	// maxPages bounds a listing (200 runs a page).
	maxPages = 50
	// OnBehalfValidity is how long the platform accepts a forwarded
	// identity after it was issued; the Manager stops forwarding it a
	// minute before.
	OnBehalfValidity = 10 * time.Minute
)

// Manager runs the instance's suites: one driver goroutine per suite that
// has not finished, each polling its group and advancing the state
// machine, saving the state after every round.
type Manager struct {
	Store    Store
	Platform Platform
	Now      func() time.Time
	Poll     time.Duration
	Logf     func(format string, args ...any)

	mu     sync.Mutex
	suites map[string]*entry
	ctx    context.Context
	wg     sync.WaitGroup
}

type entry struct {
	state State
	wake  chan struct{}
	// onBehalf is the identity header of the account that started the
	// suite, forwarded on its runs until onBehalfUntil; kept in memory
	// only (after a restart the runs are the app's own).
	onBehalf      string
	onBehalfUntil time.Time
	// summary is the group summary at the last listing, and listed when.
	summary  string
	listed   time.Time
	lastRuns []platformapi.Run
	saved    []byte
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) logf(format string, args ...any) {
	if m.Logf != nil {
		m.Logf(format, args...)
	}
}

// Start loads the saved suites and resumes every one that has not
// finished. Drivers stop when ctx is done.
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	m.ctx = ctx
	m.suites = map[string]*entry{}
	m.mu.Unlock()
	states, err := m.Store.List(m.Logf)
	if err != nil {
		return err
	}
	for _, st := range states {
		e := &entry{state: st, wake: make(chan struct{}, 1)}
		m.mu.Lock()
		m.suites[st.Def.ID] = e
		m.mu.Unlock()
		if st.FinishedAt == nil {
			m.logf("resume suite %s", st.Def.ID)
			m.spawn(st.Def.ID)
		}
	}
	return nil
}

// Wait waits for the drivers to stop.
func (m *Manager) Wait() { m.wg.Wait() }

func (m *Manager) spawn(id string) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.drive(id)
	}()
}

// Create saves a new suite and starts its driver. identity, when not
// empty, is the identity header of the account starting it, issued at
// issued.
func (m *Manager) Create(def Definition, identity string, issued time.Time) (State, error) {
	st := NewState(def)
	if err := m.Store.Save(st); err != nil {
		return State{}, err
	}
	e := &entry{state: st, wake: make(chan struct{}, 1)}
	if identity != "" {
		e.onBehalf, e.onBehalfUntil = identity, issued.Add(OnBehalfValidity-time.Minute)
	}
	m.mu.Lock()
	if m.suites == nil {
		m.mu.Unlock()
		return State{}, errors.New("suite manager not started")
	}
	m.suites[def.ID] = e
	m.mu.Unlock()
	m.spawn(def.ID)
	return st.Clone(), nil
}

// Cancel asks suite id to stop: the driver cancels its group and ends the
// cells that have not started.
func (m *Manager) Cancel(id string) (State, error) {
	m.mu.Lock()
	e, ok := m.suites[id]
	if !ok {
		m.mu.Unlock()
		return State{}, ErrNotFound
	}
	e.state = Cancel(e.state, m.now())
	st := e.state.Clone()
	m.mu.Unlock()
	if err := m.Store.Save(st); err != nil {
		return State{}, err
	}
	select {
	case e.wake <- struct{}{}:
	default:
	}
	return st, nil
}

// Get is suite id.
func (m *Manager) Get(id string) (State, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.suites[id]
	if !ok {
		return State{}, false
	}
	return e.state.Clone(), true
}

// List is every suite, newest first.
func (m *Manager) List() []State {
	m.mu.Lock()
	out := make([]State, 0, len(m.suites))
	for _, e := range m.suites {
		out = append(out, e.state.Clone())
	}
	m.mu.Unlock()
	sortNewest(out)
	return out
}

func (m *Manager) drive(id string) {
	poll := m.Poll
	if poll == 0 {
		poll = DefaultPoll
	}
	m.mu.Lock()
	e := m.suites[id]
	ctx := m.ctx
	m.mu.Unlock()
	for {
		m.round(ctx, e)
		m.mu.Lock()
		done := e.state.FinishedAt != nil
		m.mu.Unlock()
		if done {
			m.logf("suite %s finished", id)
			return
		}
		t := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-e.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

// round is one round of a suite: observe the group, advance, act; again
// while reading ended runs finished cells, so a node moves on in the round
// its step ended.
func (m *Manager) round(ctx context.Context, e *entry) {
	m.mu.Lock()
	st := e.state.Clone()
	m.mu.Unlock()
	id := st.Def.ID
	runs, ok := m.observe(ctx, e, id)
	if !ok {
		return
	}
	for pass := 0; pass < 3; pass++ {
		var acts []Action
		st, acts = Advance(st, runs, m.now())
		fetched := false
		for _, a := range acts {
			if ctx.Err() != nil {
				break
			}
			switch a.Kind {
			case ActStart:
				var run platformapi.Run
				var err error
				st, run, err = m.start(ctx, e, st, a)
				if err == nil {
					runs = append(runs, run)
					e.lastRuns = runs
				}
			case ActFetch:
				run, err := m.Platform.GetRun(ctx, a.RunID)
				if err != nil {
					m.logf("suite %s: read run %s: %v", id, a.RunID, err)
					continue
				}
				st = Recorded(st, run, m.now())
				fetched = true
			case ActCancel:
				_, err := m.Platform.CancelGroup(ctx, id)
				if pe, ok := platformapi.AsError(err); err == nil || ok && pe.Code == platformapi.CodeGroupNotFound {
					st = CancelDone(st)
				} else {
					m.logf("suite %s: cancel the group: %v", id, err)
				}
			}
		}
		m.commit(e, st)
		if !fetched {
			break
		}
	}
}

// observe returns the group's runs: the last listing when the group's
// summary has not moved since (and it is not time to list anyway), a new
// one otherwise. ok is false when the platform could not be reached.
func (m *Manager) observe(ctx context.Context, e *entry, id string) ([]platformapi.Run, bool) {
	g, err := m.Platform.Group(ctx, id)
	summary := ""
	switch pe, isPE := platformapi.AsError(err); {
	case err == nil:
		raw, _ := json.Marshal(g)
		summary = string(raw)
	case isPE && pe.Code == platformapi.CodeGroupNotFound:
		summary = "none"
	default:
		m.logf("suite %s: read the group: %v", id, err)
		return nil, false
	}
	if summary == e.summary && m.now().Sub(e.listed) < relistEvery {
		return e.lastRuns, true
	}
	var runs []platformapi.Run
	if summary != "none" {
		runs, err = m.Platform.GroupRuns(ctx, id, maxPages)
		if err != nil {
			m.logf("suite %s: list the group: %v", id, err)
			return nil, false
		}
	}
	e.summary, e.listed, e.lastRuns = summary, m.now(), runs
	return runs, true
}

// start performs a start action, forwarding the identity of the account
// that started the suite while the platform still accepts it.
func (m *Manager) start(ctx context.Context, e *entry, st State, a Action) (State, platformapi.Run, error) {
	var idle map[string]int
	if len(a.Request.Ranks) > 0 {
		if nodes, err := m.Platform.Nodes(ctx); err == nil {
			idle = map[string]int{}
			for _, n := range nodes {
				idle[n.NodeUUID] = len(n.IdleGPUs())
			}
		}
	}
	onBehalf := ""
	if e.onBehalf != "" && m.now().Before(e.onBehalfUntil) {
		onBehalf = e.onBehalf
	}
	run, err := m.Platform.StartRun(ctx, a.Request, onBehalf)
	if pe, ok := platformapi.AsError(err); ok && pe.Code == platformapi.CodeOnBehalfInvalid && onBehalf != "" {
		e.onBehalf = ""
		run, err = m.Platform.StartRun(ctx, a.Request, "")
	}
	now := m.now()
	if err != nil {
		m.logf("suite %s: start %s: %v", st.Def.ID, describe(a.Request), err)
		return StartFailed(st, a.Cell, err, now), platformapi.Run{}, err
	}
	return Started(st, a.Cell, run, idle, now), run, nil
}

func describe(r platformapi.CreateRun) string {
	if len(r.Ranks) > 0 {
		return fmt.Sprintf("%s over %d nodes", r.Job, len(r.Ranks))
	}
	return r.Job + " on " + r.NodeUUID
}

// commit keeps st as the suite's state, saving it when it changed.
func (m *Manager) commit(e *entry, st State) {
	m.mu.Lock()
	// A cancel that came in during the round wins over the round's copy.
	if e.state.CancelRequested != nil && st.CancelRequested == nil {
		st.CancelRequested = e.state.CancelRequested
	}
	m.mu.Unlock()
	// Saved before it is shown: what a reader sees has reached the disk,
	// so a restart never goes back behind it.
	if raw, err := json.Marshal(st); err == nil && string(raw) != string(e.saved) {
		if err := m.Store.Save(st); err != nil {
			m.logf("suite %s: save: %v", st.Def.ID, err)
		} else {
			e.saved = raw
		}
	}
	m.mu.Lock()
	if e.state.CancelRequested != nil && st.CancelRequested == nil {
		st.CancelRequested = e.state.CancelRequested
	}
	e.state = st
	m.mu.Unlock()
}

func sortNewest(s []State) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j].Def.CreatedAt.After(s[j-1].Def.CreatedAt); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
