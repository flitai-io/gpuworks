package apps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gpuworks.ai/gpuworks/internal/proto"
)

// Job runs: one container per run of an app's job, on the cards the server
// gave it (proto.AppJobRun). The container is created once per run ID and
// rank (JobContainerName): one that exists is adopted, never recreated; an
// exited one is reported, not run again; and one that is gone after it was
// created is a failure (proto.ErrorAppJobContainerLost), never a second
// start. A marker file in the state directory records that a run's container
// was created, and under which name, so a restarted agent that finds no
// container fails the run instead of starting it, and finds the container of
// a run whose body no longer names its rank. The exit code is the verdict.
// An exited container is kept, for its logs, until the run leaves the
// desired state.
//
// Each run has a worker goroutine of its own; the set of them has its own
// lock, apart from the app instances'.

// Container labels of a job run's container. LabelJobRank is set on the
// ranks of a run over several nodes only.
const (
	LabelJobRun      = "ai.gpuworks.job-run"
	LabelJobRank     = "ai.gpuworks.job-rank"
	LabelJobInstance = "ai.gpuworks.job-instance"
	LabelJob         = "ai.gpuworks.job"
)

// jobRankSuffix separates a run's ID from its rank in a container name.
const jobRankSuffix = "-r"

// JobContainerName is the container of rank rank of job run id over ranks
// nodes: proto.AppJobContainerPrefix + id for a run on one node, with
// "-r<rank>" after it for every rank of a run over several, so the ranks of
// one run on nodes that share a container runtime (two logical nodes on one
// host) never take each other's name.
func JobContainerName(id string, rank, ranks int) string {
	if ranks > 1 {
		return proto.AppJobContainerPrefix + id + jobRankSuffix + strconv.Itoa(rank)
	}
	return proto.AppJobContainerPrefix + id
}

// jobRunOfContainer is the run a job container's name belongs to, whatever
// its rank.
func jobRunOfContainer(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, proto.AppJobContainerPrefix)
	if !ok {
		return "", false
	}
	if proto.ValidAppJobRunID(rest) {
		return rest, true
	}
	i := strings.LastIndex(rest, jobRankSuffix)
	if i < 0 {
		return "", false
	}
	id, rank := rest[:i], rest[i+len(jobRankSuffix):]
	if !proto.ValidAppJobRunID(id) || rank == "" || strings.Trim(rank, "0123456789") != "" {
		return "", false
	}
	return id, true
}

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
// somebody else's and no runtime check is run on a card a job uses. The
// cards of the workspaces that are to run are included (workspaceCards):
// they too are the platform's.
func (m *Manager) JobCards() (idents []string, indexes []int) {
	idents, indexes = m.workspaceCards(nil, nil)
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

// cleanupJobOrphans removes job containers ("gwjob-", any rank) of runs this
// agent does not hold, and their markers. A container labelled with another
// agent's owner (one sharing this container runtime) is left alone, and so
// is every container of a run this agent holds. App and instance containers
// are never touched.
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
	held := map[string]bool{}
	for id := range m.jobs.workers {
		held[id] = true
	}
	m.jobs.mu.Unlock()
	m.sweepJobFiles(held)
	var failures []string
	for _, name := range names {
		id, isRun := jobRunOfContainer(name)
		if !strings.HasPrefix(name, proto.AppJobContainerPrefix) || (isRun && held[id]) {
			continue
		}
		other, err := m.ownedByAnother(ctx, driver, name)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		if other {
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
		if isRun {
			m.dropJobMarker(id)
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("job run orphan cleanup failed for %d container(s): %s", len(failures), strings.Join(failures, "; "))
	}
	return nil
}

// jobContainer is the container of job run id on this node, for its logs:
// the one its worker looks after, else the one its created marker names,
// else the one its body names (the name of a run on one node when there is
// none).
func (m *Manager) jobContainer(id string) string {
	m.jobs.mu.Lock()
	w := m.jobs.workers[id]
	var spec proto.AppJobRun
	if w != nil {
		if w.container != "" {
			defer m.jobs.mu.Unlock()
			return w.container
		}
		spec = w.spec
	}
	m.jobs.mu.Unlock()
	if name, ok := m.markedJobContainer(id); ok {
		return name
	}
	return JobContainerName(id, spec.Rank, spec.Ranks)
}

// The created marker of a run: written before its container is created,
// removed with the container. It holds the container's name; an empty one
// was written by an agent that named every rank's container
// proto.AppJobContainerPrefix + ID, which is then the container's name.
func (m *Manager) jobMarkerPath(id string) string {
	if m.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(m.cfg.StateDir, "apps", "jobs", id+".created")
}

func (m *Manager) writeJobMarker(id, container string) error {
	path := m.jobMarkerPath(id)
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(container+"\n"), 0o600)
}

func (m *Manager) jobMarked(id string) bool {
	_, ok := m.markedJobContainer(id)
	return ok
}

// markedJobContainer is the container the run's created marker names, and
// whether there is a marker. A marker that names no container of the run
// (empty, or written by an agent before ranks were named) names
// proto.AppJobContainerPrefix + ID.
func (m *Manager) markedJobContainer(id string) (string, bool) {
	path := m.jobMarkerPath(id)
	if path == "" {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	name := strings.TrimSpace(string(data))
	if run, ok := jobRunOfContainer(name); !ok || run != id {
		name = JobContainerName(id, 0, 0)
	}
	return name, true
}

func (m *Manager) dropJobMarker(id string) {
	if path := m.jobMarkerPath(id); path != "" {
		_ = os.Remove(path)
	}
}
