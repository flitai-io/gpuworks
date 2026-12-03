package hub

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Job runs on the hub (docs/how-to/run-apps.md): their part of a node's full
// desired state, and their status reports, persisted off the read loop in
// batches, with their pull progress kept in memory beside the instances'.

// AppJobRunStates renders a node's job runs for its full desired state
// (apps.Service.NodeJobRuns).
type AppJobRunStates func(nodeID uint) ([]proto.AppJobRun, error)

func newJobRunQueue(log *slog.Logger, st *store.Store) *nodeQueue[approw.JobRunReport] {
	q := newNodeQueue[approw.JobRunReport](log, nil)
	q.applyBatch = func(batch map[string]approw.JobRunReport) error {
		reports := make([]approw.JobRunReport, 0, len(batch))
		for _, r := range batch {
			reports = append(reports, r)
		}
		return st.ApplyAppJobRunStatuses(reports)
	}
	q.supersede = supersedeJobRunReport
	return q
}

// supersedeJobRunReport is the report that waits once newer arrives while
// older still waits: newer, carrying older's progress file when it carries
// none of its own and comes from the same node. The agent sends a progress
// file only when it changed, so a running report with the job's last
// progress followed at once by its final report would otherwise lose it.
func supersedeJobRunReport(older, newer approw.JobRunReport) approw.JobRunReport {
	if newer.Status.ProgressFile == nil && older.NodeID == newer.NodeID {
		newer.Status.ProgressFile = older.Status.ProgressFile
	}
	return newer
}

// SetAppJobRuns wires how a node's job runs are rendered for its full
// desired state. Without it a node's desired state carries no job run.
func (h *Hub) SetAppJobRuns(runs AppJobRunStates) {
	if h.apps == nil {
		h.apps = newHubApps(h.log, h.store)
	}
	h.apps.mu.Lock()
	h.apps.runs = runs
	h.apps.mu.Unlock()
}

func (h *Hub) appJobRunStates() AppJobRunStates {
	if h.apps == nil {
		return nil
	}
	h.apps.mu.RLock()
	defer h.apps.mu.RUnlock()
	return h.apps.runs
}

// handleStatusAppJob queues a run's report; the read loop never waits on the
// store. A report lands only on a run placed on this node. Only the newest
// report of a run per node waits: a final state is reported once the container
// exited and nothing follows it, and an older one superseded by it says
// less.
func (s *Session) handleStatusAppJob(raw json.RawMessage) {
	var st proto.AppJobRunStatus
	if err := json.Unmarshal(raw, &st); err != nil || !proto.ValidAppJobRunID(st.ID) {
		s.hub.log.Warn("bad status.app_job", "node", s.NodeUUID, "err", err)
		return
	}
	if s.hub.apps == nil {
		return
	}
	s.hub.apps.record(proto.AppStatus{ID: st.ID, State: st.State, Progress: st.Progress})
	s.hub.apps.jobQueue.submit(jobRunQueueKey(st.ID, s.NodeUUID), approw.JobRunReport{NodeID: s.nodeID, Status: st})
}

// jobRunQueueKey is the pending slot of a run's report from one node: each
// rank of a run over several nodes reports under the run's ID, so the slot
// is the run and the node, or one node's final report would replace
// another's still waiting and that rank would never be recorded as ended.
func jobRunQueueKey(runID, nodeUUID string) string {
	return runID + "\x00" + nodeUUID
}

// fillAppJobRuns adds the node's job runs to its full desired state, only for
// an agent that runs jobs. A failure fails the replay: a desired state
// without the node's runs would have the agent stop and remove their
// containers.
func (s *Session) fillAppJobRuns(nodeID uint, ds *proto.DesiredState) error {
	runs := s.hub.appJobRunStates()
	if runs == nil || !s.HasCap(proto.CapAppJobs) {
		ds.AppJobRuns = nil
		return nil
	}
	out, err := runs(nodeID)
	if err != nil {
		return err
	}
	ds.AppJobRuns = out
	return nil
}

// runQueues drains the app instances', the job runs' and the workspaces' report queues until
// ctx ends, and returns once both have stopped.
func (a *hubApps) runQueues(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); a.jobQueue.run(ctx) }()
	wg.Add(1)
	go func() { defer wg.Done(); a.ws.queue.run(ctx) }()
	a.queue.run(ctx)
	wg.Wait()
}
