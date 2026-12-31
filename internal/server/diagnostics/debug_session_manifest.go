package diagnostics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// sessionFromRecord builds a DebugSession from the database record, hydrating
// configuration, node status, and byte/request counters from the on-disk
// session.json when this member ran the session. The database record remains
// authoritative for Open/Ended/EndedAt so a session closed after a crash or
// leader change never reads as still open.
func (m *Manager) sessionFromRecord(rec SessionRecord) DebugSession {
	out := DebugSession{
		ID:        rec.ID,
		StartedBy: rec.StartedBy,
		StartedAt: rec.StartedAt,
		Until:     rec.Until,
		Open:      rec.Ended == "",
		Ended:     rec.Ended,
		EndedAt:   rec.EndedAt,
		Nodes:     []NodeDebug{},
	}
	manifest, ok := m.readSessionManifest(rec.ID)
	if !ok {
		return out
	}
	out.MaxBytes = manifest.MaxBytes
	out.DeploymentIDs = manifest.DeploymentIDs
	out.NodeUUIDs = manifest.NodeUUIDs
	if manifest.Nodes != nil {
		out.Nodes = manifest.Nodes
	}
	out.ServerLogBytes = manifest.ServerLogBytes
	out.RequestBytes = manifest.RequestBytes
	out.Requests = manifest.Requests
	if manifest.Open && rec.Ended != "" {
		logBytes, reqBytes, reqCount := m.measureSessionDiskUsage(rec.ID)
		out.ServerLogBytes = max(out.ServerLogBytes, logBytes)
		out.RequestBytes = max(out.RequestBytes, reqBytes)
		out.Requests = max(out.Requests, reqCount)
	}
	return out
}

// readSessionManifest reads the on-disk session.json for id if present locally.
func (m *Manager) readSessionManifest(id string) (DebugSession, bool) {
	if !validID(id) {
		return DebugSession{}, false
	}
	raw, err := os.ReadFile(filepath.Join(m.DebugDir(), id, "session.json"))
	if err != nil {
		return DebugSession{}, false
	}
	var s DebugSession
	if json.Unmarshal(raw, &s) != nil {
		return DebugSession{}, false
	}
	if s.ID != "" && s.ID != id {
		return DebugSession{}, false
	}
	return s, true
}

// repairSessionManifests closes every local session.json left open but
// own's, whether or not its record is still open: another member's term may
// have ended the record.
func (m *Manager) repairSessionManifests(own string, reason EndReason, endedAt time.Time) {
	dirs, _ := os.ReadDir(m.DebugDir())
	for _, d := range dirs {
		if d.Name() != own {
			m.repairSessionManifest(d.Name(), reason, endedAt)
		}
	}
}

// repairSessionManifest closes a local session.json left open by a process
// that stopped before it could write its final manifest, refreshing its
// counters from the files on disk.
func (m *Manager) repairSessionManifest(id string, reason EndReason, endedAt time.Time) {
	manifest, ok := m.readSessionManifest(id)
	if !ok || !manifest.Open {
		return
	}
	logBytes, reqBytes, reqCount := m.measureSessionDiskUsage(id)
	manifest.Open = false
	manifest.Ended = reason
	t := endedAt.UTC()
	manifest.EndedAt = &t
	manifest.ServerLogBytes = max(manifest.ServerLogBytes, logBytes)
	manifest.RequestBytes = max(manifest.RequestBytes, reqBytes)
	manifest.Requests = max(manifest.Requests, reqCount)
	m.writeManifest(filepath.Join(m.DebugDir(), id), manifest)
}

// measureSessionDiskUsage sums the server log and recorded request files on
// disk for session id.
func (m *Manager) measureSessionDiskUsage(id string) (serverLogBytes, requestBytes, requests int64) {
	dir := filepath.Join(m.DebugDir(), id)
	if info, err := os.Stat(filepath.Join(dir, "server.log")); err == nil && !info.IsDir() {
		serverLogBytes = info.Size()
	}
	entries, err := os.ReadDir(filepath.Join(dir, "requests"))
	if err != nil {
		return serverLogBytes, 0, 0
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		if info, err := e.Info(); err == nil {
			requests++
			requestBytes += info.Size()
		}
	}
	return serverLogBytes, requestBytes, requests
}
