package hub

import (
	"encoding/json"
	"log/slog"
	"net"
	"sync"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// App instances on the hub (docs/how-to/run-apps.md): their status reports,
// persisted off the read loop in batches; their pull progress, kept in
// memory only; their part of a node's full desired state; and the gateway
// streams apps open (gateway.go).

// AppStates renders a node's app instances for its full desired state
// (apps.Service.NodeAppStates).
type AppStates func(nodeID uint) ([]proto.AppDesiredState, error)

// GatewayConnHandler serves one gateway stream as one HTTP connection from
// app instance appID on node nodeUUID. It owns c and must close it.
type GatewayConnHandler func(nodeUUID, appID string, c net.Conn)

// hubApps is what the hub holds for apps.
type hubApps struct {
	mu      sync.RWMutex
	states  AppStates
	gateway GatewayConnHandler
	// progress is each pulling instance's progress, by instance ID; an
	// entry goes when its instance reports another state or is deleted.
	progress map[string]float64
	// queue persists reports, the newest per instance.
	queue *nodeQueue[approw.StatusReport]
	// runs renders a node's job runs (app_jobs.go); jobQueue persists their
	// reports, the newest per run.
	runs     AppJobRunStates
	jobQueue *nodeQueue[approw.JobRunReport]
	// ws are the workspaces (app_workspaces.go).
	ws *hubWorkspaces
}

func newHubApps(log *slog.Logger, st *store.Store) *hubApps {
	a := &hubApps{progress: map[string]float64{}}
	a.queue = newNodeQueue[approw.StatusReport](log, nil)
	a.queue.applyBatch = func(batch map[string]approw.StatusReport) error {
		reports := make([]approw.StatusReport, 0, len(batch))
		for _, r := range batch {
			reports = append(reports, r)
		}
		return st.ApplyAppStatuses(reports)
	}
	a.jobQueue = newJobRunQueue(log, st)
	a.ws = newHubWorkspaces(log, st)
	return a
}

// SetApps wires apps: how a node's instances are rendered for its full
// desired state, and who serves the gateway streams. Without them a node's
// desired state carries no app, and gateway streams are reset.
func (h *Hub) SetApps(states AppStates, gateway GatewayConnHandler) {
	if h.apps == nil {
		h.apps = newHubApps(h.log, h.store)
	}
	h.apps.mu.Lock()
	h.apps.states, h.apps.gateway = states, gateway
	h.apps.mu.Unlock()
}

func (h *Hub) appStates() AppStates {
	if h.apps == nil {
		return nil
	}
	h.apps.mu.RLock()
	defer h.apps.mu.RUnlock()
	return h.apps.states
}

func (h *Hub) gatewayHandler() GatewayConnHandler {
	if h.apps == nil {
		return nil
	}
	h.apps.mu.RLock()
	defer h.apps.mu.RUnlock()
	return h.apps.gateway
}

// AppProgress is an instance's pull progress as its node last reported it,
// while it is pulling.
func (h *Hub) AppProgress(id string) (float64, bool) {
	if h.apps == nil {
		return 0, false
	}
	h.apps.mu.RLock()
	defer h.apps.mu.RUnlock()
	progress, ok := h.apps.progress[id]
	return progress, ok
}

// ForgetAppProgress drops a deleted instance's progress.
func (h *Hub) ForgetAppProgress(id string) {
	if h.apps == nil {
		return
	}
	h.apps.mu.Lock()
	delete(h.apps.progress, id)
	h.apps.mu.Unlock()
}

func (a *hubApps) record(st proto.AppStatus) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if st.State != proto.AppPulling {
		delete(a.progress, st.ID)
		return
	}
	a.progress[st.ID] = st.Progress
}

// handleStatusApp queues an instance's report; the read loop never waits on
// the store. A report lands only on an instance placed on this node.
func (s *Session) handleStatusApp(raw json.RawMessage) {
	var st proto.AppStatus
	if err := json.Unmarshal(raw, &st); err != nil || !proto.ValidAppID(st.ID) {
		s.hub.log.Warn("bad status.app", "node", s.NodeUUID, "err", err)
		return
	}
	if s.hub.apps == nil {
		return
	}
	s.hub.apps.record(st)
	s.hub.apps.queue.submit(st.ID, approw.StatusReport{NodeID: s.nodeID, Status: st})
}

// fillApps adds the node's app instances to its full desired state, only for
// an agent that runs apps, and without the sandbox for one that cannot give
// it. A failure fails the replay: a desired state without the node's apps
// would have the agent remove their containers.
func (s *Session) fillApps(nodeID uint, ds *proto.DesiredState) error {
	states := s.hub.appStates()
	if states == nil || !s.HasCap(proto.CapApps) {
		ds.Apps = nil
		return nil
	}
	apps, err := states(nodeID)
	if err != nil {
		return err
	}
	if !s.HasCap(proto.CapAppsSandbox) {
		for i := range apps {
			apps[i].Sandbox, apps[i].SandboxLimits = false, nil
		}
	}
	ds.Apps = apps
	return nil
}
