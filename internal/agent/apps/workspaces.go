package apps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"gpuworks.ai/gpuworks/internal/proto"
)

// Workspaces (proto.AppWorkspace): long-lived containers an app instance
// created through the platform API. A workspace's container is created once
// per generation and then only started and stopped, so its writable layer -
// the user's files - survives a stop; an existing one is adopted after an
// agent restart, and one that went missing after it was created is a
// failure (proto.ErrorWorkspaceContainerLost), never silently recreated.
// When a start claims other cards than the container was created with (its
// Binding changed), the stopped container's writable layer is committed to
// a node-local image and the container created again from it with the new
// cards ("rebind"). A workspace container no desired state names is left
// alone: the orphan sweeps never remove one.
//
// Each workspace has a worker goroutine of its own; the set of them has its
// own lock, apart from the app instances' and the job runs'.

// Container labels of a workspace's container.
const (
	LabelWorkspace           = "ai.gpuworks.workspace"
	LabelWorkspaceGeneration = "ai.gpuworks.workspace-generation"
	LabelWorkspaceBinding    = "ai.gpuworks.workspace-binding"
	LabelWorkspaceInstance   = "ai.gpuworks.workspace-instance"
)

// WorkspaceContainerName is the container of workspace id.
func WorkspaceContainerName(id string) string { return proto.AppWorkspaceContainerPrefix + id }

// workspaceSet is the node's workspaces.
type workspaceSet struct {
	mu      sync.Mutex
	workers map[string]*workspaceWorker
}

// ApplyWorkspacesSync applies the workspace part of a full desired state:
// every listed workspace is brought along and reports its last status
// again; a worker of a workspace no longer listed stops looking after it
// (its container is left as it is: the server lists every workspace that
// still exists, a deleted one with Desired deleted until its removal was
// reported).
func (m *Manager) ApplyWorkspacesSync(_ context.Context, specs []proto.AppWorkspace) {
	m.workspaces.mu.Lock()
	defer m.workspaces.mu.Unlock()
	keep := map[string]bool{}
	for _, spec := range specs {
		if !proto.ValidAppWorkspaceID(spec.ID) {
			m.log.Warn("workspace with an invalid id ignored", "id", spec.ID)
			continue
		}
		keep[spec.ID] = true
		m.upsertWorkspaceLocked(spec)
	}
	for id, w := range m.workspaces.workers {
		if !keep[id] {
			w.dropped = true
			if w.cancelAttempt != nil {
				w.cancelAttempt()
			}
			delete(m.workspaces.workers, id)
		}
		w.resend = true
		w.wake()
	}
}

// ApplyWorkspacesUpdate applies workspace bodies of an incremental update.
func (m *Manager) ApplyWorkspacesUpdate(specs []proto.AppWorkspace) {
	m.workspaces.mu.Lock()
	defer m.workspaces.mu.Unlock()
	for _, spec := range specs {
		if !proto.ValidAppWorkspaceID(spec.ID) {
			m.log.Warn("workspace with an invalid id ignored", "id", spec.ID)
			continue
		}
		m.upsertWorkspaceLocked(spec)
	}
}

// upsertWorkspaceLocked hands a body to its worker. A change of what the
// workspace is to be (desired state, generation, binding, a new start, a
// new snapshot) interrupts what the worker is doing and clears a failure it
// holds to. A new start of a body the worker already held restarts a
// container that still runs (a stop and a start merged into one body); the
// first body a worker gets (an agent that restarted) adopts the container
// as it is.
func (m *Manager) upsertWorkspaceLocked(spec proto.AppWorkspace) {
	if m.ctx.Err() != nil {
		return // closed
	}
	w := m.workspaces.workers[spec.ID]
	if w == nil {
		w = &workspaceWorker{m: m, id: spec.ID, kick: make(chan struct{}, 1)}
		m.workspaces.workers[spec.ID] = w
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			w.run()
		}()
	}
	changed := !w.known || w.spec.Desired != spec.Desired || w.spec.Generation != spec.Generation ||
		w.spec.Binding != spec.Binding || w.spec.Start != spec.Start || snapshotSeq(w.spec.Snapshot) != snapshotSeq(spec.Snapshot)
	if w.known && spec.Start != w.spec.Start && spec.Desired == proto.WorkspaceDesiredRunning {
		w.restart = true
	}
	w.spec, w.known = spec, true
	if changed {
		w.fresh = true
		if w.cancelAttempt != nil {
			w.cancelAttempt()
		}
	}
	w.wake()
}

func snapshotSeq(s *proto.AppWorkspaceSnapshot) int64 {
	if s == nil {
		return 0
	}
	return s.Seq
}

// WorkspaceIDs are the workspaces this agent looks after, sorted.
func (m *Manager) WorkspaceIDs() []string {
	m.workspaces.mu.Lock()
	defer m.workspaces.mu.Unlock()
	out := make([]string, 0, len(m.workspaces.workers))
	for id := range m.workspaces.workers {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// workspaceCards adds the cards of the workspaces that are to run (and have
// not failed) to idents and indexes (JobCards): the platform's own, never
// somebody else's process.
func (m *Manager) workspaceCards(idents []string, indexes []int) ([]string, []int) {
	m.workspaces.mu.Lock()
	defer m.workspaces.mu.Unlock()
	for _, w := range m.workspaces.workers {
		if !w.known || w.spec.Desired != proto.WorkspaceDesiredRunning || w.failed {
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

// workspaceMarker is what the agent remembers of a workspace's container in
// its state directory (apps/workspaces/<id>.json): the generation and
// binding the container was created with, that it was created, the image
// it was created from, a binding image a rebind committed but did not yet
// create the container from, the environment keys the device grant set (a
// rebind blanks the ones the new grant does not set: the committed image
// carries them), and the last snapshot taken.
type workspaceMarker struct {
	Generation  int64    `json:"generation"`
	Binding     int64    `json:"binding"`
	Created     bool     `json:"created"`
	Image       string   `json:"image,omitempty"`
	RebindImage string   `json:"rebind_image,omitempty"`
	GrantEnv    []string `json:"grant_env,omitempty"`
	SnapshotSeq int64    `json:"snapshot_seq,omitempty"`
}

func (m *Manager) workspaceMarkerPath(id string) string {
	if m.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(m.cfg.StateDir, "apps", "workspaces", id+".json")
}

// readWorkspaceMarker reads the marker; a missing or unreadable one is the
// zero marker.
func (m *Manager) readWorkspaceMarker(id string) workspaceMarker {
	var mk workspaceMarker
	path := m.workspaceMarkerPath(id)
	if path == "" {
		return mk
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &mk) != nil {
		return workspaceMarker{}
	}
	return mk
}

// writeWorkspaceMarker replaces the marker atomically.
func (m *Manager) writeWorkspaceMarker(id string, mk workspaceMarker) error {
	path := m.workspaceMarkerPath(id)
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(mk)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (m *Manager) dropWorkspaceMarker(id string) {
	if path := m.workspaceMarkerPath(id); path != "" {
		_ = os.Remove(path)
	}
}
