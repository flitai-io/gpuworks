package hub

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Workspaces on the hub (ADR 0154): their part of a node's full desired
// state, their status reports persisted off the read loop in batches, and
// what is kept in memory only: pull progress and the latest CPU and memory
// sample of each running workspace.

// AppWorkspaceStates renders a node's workspaces for its full desired state
// (apps.Service.NodeWorkspaces).
type AppWorkspaceStates func(nodeID uint) ([]proto.AppWorkspace, error)

// WorkspaceSample is approw.WorkspaceSample: a workspace's latest CPU and
// memory sample, as its node reported it, and when it arrived.
type WorkspaceSample = approw.WorkspaceSample

// workspaceSamplesMax bounds the samples kept; past it the map starts over.
const workspaceSamplesMax = 8192

// hubWorkspaces is the hub's workspace state, with its own lock.
type hubWorkspaces struct {
	mu       sync.RWMutex
	render   AppWorkspaceStates
	samples  map[string]WorkspaceSample
	progress map[string]float64
	queue    *nodeQueue[approw.WorkspaceReport]
}

func newHubWorkspaces(log *slog.Logger, st *store.Store) *hubWorkspaces {
	w := &hubWorkspaces{samples: map[string]WorkspaceSample{}, progress: map[string]float64{}}
	w.queue = newNodeQueue[approw.WorkspaceReport](log, nil)
	w.queue.applyBatch = func(batch map[string]approw.WorkspaceReport) error {
		reports := make([]approw.WorkspaceReport, 0, len(batch))
		for _, r := range batch {
			reports = append(reports, r)
		}
		return st.ApplyAppWorkspaceStatuses(reports)
	}
	return w
}

// SetAppWorkspaces wires how a node's workspaces are rendered for its full
// desired state. Without it a node's desired state carries no workspace.
func (h *Hub) SetAppWorkspaces(render AppWorkspaceStates) {
	if h.apps == nil {
		h.apps = newHubApps(h.log, h.store)
	}
	h.apps.ws.mu.Lock()
	h.apps.ws.render = render
	h.apps.ws.mu.Unlock()
}

func (h *Hub) appWorkspaceStates() AppWorkspaceStates {
	if h.apps == nil {
		return nil
	}
	h.apps.ws.mu.RLock()
	defer h.apps.ws.mu.RUnlock()
	return h.apps.ws.render
}

// WorkspaceSample is workspace id's latest CPU and memory sample.
func (h *Hub) WorkspaceSample(id string) (WorkspaceSample, bool) {
	if h.apps == nil {
		return WorkspaceSample{}, false
	}
	h.apps.ws.mu.RLock()
	defer h.apps.ws.mu.RUnlock()
	s, ok := h.apps.ws.samples[id]
	return s, ok
}

// WorkspaceProgress is a pulling workspace's progress.
func (h *Hub) WorkspaceProgress(id string) (float64, bool) {
	if h.apps == nil {
		return 0, false
	}
	h.apps.ws.mu.RLock()
	defer h.apps.ws.mu.RUnlock()
	p, ok := h.apps.ws.progress[id]
	return p, ok
}

// ForgetWorkspace drops what is kept in memory of a deleted workspace.
func (h *Hub) ForgetWorkspace(id string) {
	if h.apps == nil {
		return
	}
	h.apps.ws.mu.Lock()
	delete(h.apps.ws.samples, id)
	delete(h.apps.ws.progress, id)
	h.apps.ws.mu.Unlock()
}

func (w *hubWorkspaces) record(st proto.AppWorkspaceStatus, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if st.State == proto.WorkspacePulling {
		w.progress[st.ID] = st.Progress
	} else {
		delete(w.progress, st.ID)
	}
	switch {
	case st.State != proto.WorkspaceRunning && st.State != proto.WorkspaceSnapshotting:
		delete(w.samples, st.ID)
	case st.CPUPercent != nil || st.MemoryBytes != nil:
		if len(w.samples) >= workspaceSamplesMax {
			w.samples = map[string]WorkspaceSample{}
		}
		w.samples[st.ID] = WorkspaceSample{CPUPercent: st.CPUPercent, MemoryBytes: st.MemoryBytes, At: now}
	}
}

// handleAppStatus dispatches the status of an app instance, a job run or
// a workspace to its handler.
func (s *Session) handleAppStatus(t string, raw json.RawMessage) {
	switch t {
	case proto.TStatusApp:
		s.handleStatusApp(raw)
	case proto.TStatusAppJob:
		s.handleStatusAppJob(raw)
	case proto.TStatusAppWorkspace:
		s.handleStatusAppWorkspace(raw)
	}
}

// handleStatusAppWorkspace queues a workspace's report; the read loop never
// waits on the store. A report lands only on a workspace placed on this
// node. A report that only carries a new sample is kept in memory and not
// queued: it says nothing the store keeps.
func (s *Session) handleStatusAppWorkspace(raw json.RawMessage) {
	var st proto.AppWorkspaceStatus
	if err := json.Unmarshal(raw, &st); err != nil || !proto.ValidAppWorkspaceID(st.ID) {
		s.hub.log.Warn("bad status.app_workspace", "node", s.NodeUUID, "err", err)
		return
	}
	if s.hub.apps == nil {
		return
	}
	s.hub.apps.ws.record(st, s.hub.now())
	r := approw.WorkspaceReport{NodeID: s.nodeID, ID: st.ID, State: st.State, Generation: st.Generation, Binding: st.Binding,
		Start: st.Start, Container: st.Container, Code: st.Code, Message: st.Message, Removed: st.Removed}
	if sn := st.Snapshot; sn != nil {
		r.Snapshot = &approw.WorkspaceSnapshotReport{Seq: sn.Seq, State: sn.State, ImageID: sn.ImageID, SizeBytes: sn.SizeBytes,
			Code: sn.Code, Message: sn.Message}
	}
	// One pending report per workspace and node, as a run's: a node that
	// no longer holds the workspace (its report is dropped) never replaces
	// the pending report of the node that does.
	s.hub.apps.ws.queue.submit(jobRunQueueKey(st.ID, s.NodeUUID), r)
}

// fillAppWorkspaces adds the node's workspaces to its full desired state,
// only for an agent that runs them. A failure fails the replay.
func (s *Session) fillAppWorkspaces(nodeID uint, ds *proto.DesiredState) error {
	render := s.hub.appWorkspaceStates()
	if render == nil || !s.HasCap(proto.CapAppWorkspaces) {
		ds.AppWorkspaces = nil
		return nil
	}
	out, err := render(nodeID)
	if err != nil {
		return err
	}
	ds.AppWorkspaces = out
	return nil
}
