package apps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"gpuworks.ai/gpuworks/internal/proto"
)

// Job runs: one container per run of an app's job, on the cards the server
// gave it (proto.AppJobRun). The container is created once per run ID: one
// that exists for the ID is adopted, never recreated; an exited one is
// reported, not run again; and one that is gone after it was created is a
// failure (proto.ErrorAppJobContainerLost), never a second start. A marker
// file in the state directory records that a run's container was created,
// so a restarted agent that finds no container fails the run instead of
// starting it. The exit code is the verdict. An exited container is kept,
// for its logs, until the run leaves the desired state.
//
// Each run has a worker goroutine of its own; the set of them has its own
// lock, apart from the app instances'.

// Container labels of a job run's container.
const (
	LabelJobRun      = "ai.gpuworks.job-run"
	LabelJobInstance = "ai.gpuworks.job-instance"
	LabelJob         = "ai.gpuworks.job"
)

// JobContainerName is the container of a job run.
func JobContainerName(id string) string { return proto.AppJobContainerPrefix + id }

// jobSet is the node's job runs.
type jobSet struct {
	mu      sync.Mutex
	workers map[string]*jobWorker
}

// ApplyJobRunsSync applies the job run part of a full desired state: every
// listed run is brought along, every other one this agent holds is removed
// (its container with it), and every worker reports its last status again.
// With orphanCleanup it also removes the job containers ("gwjob-") of runs
// this agent does not hold, under the rule app containers follow
// (CleanupOrphans).
func (m *Manager) ApplyJobRunsSync(ctx context.Context, runs []proto.AppJobRun, orphanCleanup bool) {
	m.jobs.mu.Lock()
	keep := map[string]bool{}
	for _, run := range runs {
		if !proto.ValidAppJobRunID(run.ID) {
			m.log.Warn("job run with an invalid id ignored", "id", run.ID)
			continue
		}
		keep[run.ID] = true
		m.upsertJobLocked(run)
	}
	for id, w := range m.jobs.workers {
		if !keep[id] {
			m.removeJobLocked(id)
		}
		w.resend = true
		w.wake()
	}
	m.jobs.mu.Unlock()
	if !orphanCleanup {
		return
	}
	if err := m.cleanupJobOrphans(ctx); err != nil {
		m.log.Warn("job run orphan container cleanup failed; leaked containers may remain", "err", err)
	}
}

// ApplyJobRunsUpdate applies an incremental update: runs to bring along,
// and runs whose containers go.
func (m *Manager) ApplyJobRunsUpdate(runs []proto.AppJobRun, removed []string) {
	m.jobs.mu.Lock()
	defer m.jobs.mu.Unlock()
	for _, run := range runs {
		if !proto.ValidAppJobRunID(run.ID) {
			m.log.Warn("job run with an invalid id ignored", "id", run.ID)
			continue
		}
		m.upsertJobLocked(run)
	}
	for _, id := range removed {
		if !proto.ValidAppJobRunID(id) {
			m.log.Warn("removal of a job run with an invalid id ignored", "id", id)
			continue
		}
		m.removeJobLocked(id)
	}
}

// upsertJobLocked hands a run's body to its worker. The first body a worker
// gets is what it creates the container from; a later one only says more
// about the run's course (a cancel, its end, the other ranks being ready),
// so only those changes interrupt what the worker is doing.
func (m *Manager) upsertJobLocked(run proto.AppJobRun) {
	if m.ctx.Err() != nil {
		return // closed
	}
	w := m.jobs.workers[run.ID]
	if w == nil {
		w = m.startJobWorkerLocked(run.ID)
	}
	changed := !w.known || w.removed || w.spec.Cancel != run.Cancel || w.spec.Done != run.Done || w.spec.WaitForRanks != run.WaitForRanks
	if !w.known {
		w.spec = run
	} else {
		w.spec.Cancel, w.spec.Done, w.spec.Started = run.Cancel, run.Done, w.spec.Started || run.Started
		w.spec.WaitForRanks = run.WaitForRanks
		if run.CancelGraceSeconds > 0 {
			w.spec.CancelGraceSeconds = run.CancelGraceSeconds
		}
	}
	w.known, w.removed = true, false
	if changed && w.cancelAttempt != nil {
		w.cancelAttempt()
	}
	w.wake()
}

func (m *Manager) removeJobLocked(id string) {
	if m.ctx.Err() != nil {
		return // closed
	}
	w := m.jobs.workers[id]
	if w == nil {
		w = m.startJobWorkerLocked(id)
	}
	if w.removed {
		return
	}
	w.removed = true
	if w.cancelAttempt != nil {
		w.cancelAttempt()
	}
	w.wake()
}

func (m *Manager) startJobWorkerLocked(id string) *jobWorker {
	w := &jobWorker{m: m, id: id, kick: make(chan struct{}, 1)}
	m.jobs.workers[id] = w
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		w.run()
	}()
	return w
}

// forgetJob drops a worker whose run was removed, unless it was added again
// meanwhile; it reports whether the worker is done.
func (m *Manager) forgetJob(w *jobWorker) bool {
	m.jobs.mu.Lock()
	defer m.jobs.mu.Unlock()
	if !w.removed {
		return false
	}
	if m.jobs.workers[w.id] == w {
		delete(m.jobs.workers, w.id)
	}
	return true
}

// JobRunIDs are the job runs this agent holds (removals in progress
// included), sorted.
func (m *Manager) JobRunIDs() []string {
	m.jobs.mu.Lock()
	defer m.jobs.mu.Unlock()
	out := make([]string, 0, len(m.jobs.workers))
	for id := range m.jobs.workers {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// JobCards are the cards this node's job runs hold now: from the moment a
// run that has not ended arrives until its container exits (or it is
// canceled, or removed). By hardware identity where the server sent one for
// every card of the run, by device index otherwise. The card occupancy
// reads them as this agent's own, so a job's process is never taken for
// somebody else's and no runtime check is run on a card a job uses.
func (m *Manager) JobCards() (idents []string, indexes []int) {
	m.jobs.mu.Lock()
	defer m.jobs.mu.Unlock()
	for _, w := range m.jobs.workers {
		if !w.holds() {
			continue
		}
		if len(w.spec.GPUIdents) > 0 && len(w.spec.GPUIdents) == len(w.spec.GPUIndexes) {
			idents = append(idents, w.spec.GPUIdents...)
			continue
		}
		indexes = append(indexes, w.spec.GPUIndexes...)
	}
	return idents, indexes
}

// cleanupJobOrphans removes job containers ("gwjob-") of runs this agent
// does not hold, and their markers. App and instance containers are never
// touched.
func (m *Manager) cleanupJobOrphans(ctx context.Context) error {
	driver := m.driver()
	if driver == nil {
		return fmt.Errorf("no container runtime is configured")
	}
	names, err := driver.ListContainers(ctx)
	if err != nil {
		return fmt.Errorf("list containers for job run orphan cleanup: %w", err)
	}
	m.jobs.mu.Lock()
	keep := map[string]bool{}
	for id := range m.jobs.workers {
		keep[JobContainerName(id)] = true
	}
	m.jobs.mu.Unlock()
	var failures []string
	for _, name := range names {
		if !strings.HasPrefix(name, proto.AppJobContainerPrefix) || keep[name] {
			continue
		}
		m.log.Info("removing orphan job run container", "name", name)
		if err := driver.Stop(ctx, name); err != nil {
			m.log.Warn("orphan job run container stop failed", "name", name, "err", err)
		}
		if err := driver.Remove(ctx, name); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		if id := strings.TrimPrefix(name, proto.AppJobContainerPrefix); proto.ValidAppJobRunID(id) {
			m.dropJobMarker(id)
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("job run orphan cleanup failed for %d container(s): %s", len(failures), strings.Join(failures, "; "))
	}
	return nil
}

// The created marker of a run: written before its container is created,
// removed with the container.
func (m *Manager) jobMarkerPath(id string) string {
	if m.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(m.cfg.StateDir, "apps", "jobs", id+".created")
}

func (m *Manager) writeJobMarker(id string) error {
	path := m.jobMarkerPath(id)
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, nil, 0o600)
}

func (m *Manager) jobMarked(id string) bool {
	path := m.jobMarkerPath(id)
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

func (m *Manager) dropJobMarker(id string) {
	if path := m.jobMarkerPath(id); path != "" {
		_ = os.Remove(path)
	}
}
