package hub

import (
	"encoding/hex"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// recordHandshakeFacts persists what an agent's hello says about its node.
// It runs before the node reads as online, exactly as in the single-lane path
// where register ran after the whole handshake, so its agent version, remote
// address and models directory are already on record by then.
func (s *Session) recordHandshakeFacts(n *store.Node, hello proto.Hello) {
	if err := s.hub.store.SetNodeAgentInfo(n.UUID, hello.Version, s.remote, hello.ConnectMode); err != nil {
		s.hub.log.Warn("persist agent handshake info failed", "node", n.UUID, "err", err)
	}
	if dir := strings.TrimSpace(hello.OwnModelsDir); dir != "" {
		// The node's first model download must already go to a directory its
		// agent can write.
		if err := s.hub.store.EnsureNodeOwnModelsDir(n, dir); err != nil {
			s.hub.log.Warn("record node models directory failed", "node", n.UUID, "err", err)
		}
	}
	if id := proto.NormalizeHostSystemUUID(hello.HostSystemUUID); id != "" && id != n.HostSystemUUID {
		// Written only when it differs from the row authentication already
		// read, so a routine reconnect adds no write; an empty value (an old
		// or non-root agent) keeps what an earlier agent reported.
		if _, err := s.hub.store.SetNodeHostSystemUUID(n.UUID, id); err != nil {
			s.hub.log.Warn("record node host system uuid failed", "node", n.UUID, "err", err)
		}
	}
	if n.Name == "" && strings.TrimSpace(hello.Hostname) != "" {
		// The first observed hostname is a useful default display name. Once a
		// user sets Name, it is never overwritten by reconnects.
		_ = s.hub.store.SetNodeNameIfEmpty(n.UUID, hello.Hostname)
	}
}

// A host (even together with a model directory) can serve several nodes.
// Older agents can only identify the process that sent the refused hello.
func noticeSource(hello proto.Hello) string {
	if len(hello.InstallationID) == 32 {
		if _, err := hex.DecodeString(hello.InstallationID); err == nil {
			return "install:" + strings.ToLower(hello.InstallationID)
		}
	}
	if id := hello.InstanceID; id != "" && len(id) <= maxInstanceIDLen {
		return "process:" + id
	}
	return ""
}

// Consult the authenticated node records before an unauthenticated hello can
// be attributed to whichever node happens to reconnect first.
func (s *Session) recordControlReject(hello proto.Hello) {
	source, hint := s.noticeSource, hello.NodeUUID
	if id, ok := strings.CutPrefix(source, "install:"); ok {
		owners, err := s.hub.store.NodeAgentInstallationOwners(id)
		switch {
		case err != nil || len(owners) > 1:
			source = ""
		case len(owners) == 1:
			if hint != "" && hint != owners[0] {
				source = ""
			}
			hint = owners[0]
		}
	}
	s.hub.recordReject(hello.NodeToken, proto.RejectBadToken, s.remote, source, hint)
}

func (s *Session) rememberInstallation(n *store.Node) {
	if id, ok := strings.CutPrefix(s.noticeSource, "install:"); ok && id != n.AgentInstallationID {
		if err := s.hub.store.SetNodeAgentInstallationID(n.UUID, id); err != nil {
			s.hub.log.Warn("record agent installation id failed", "node", n.UUID, "err", err)
			s.noticeSource = ""
		}
	}
}

// Keep recent session owners for late data hellos after a token rotation,
// with the same bound as the refusal history. Neither holds a live session.
func appendRecent[T any](history []T, item T) []T {
	const limit = 64
	if len(history) == limit {
		copy(history, history[1:])
		history = history[:limit-1]
	}
	return append(history, item)
}

type sessionOwner struct{ id, nodeUUID, noticeSource string }

func (h *Hub) rememberOwnerLocked(s *Session) {
	if s != nil && (s.sessionID != "" || s.noticeSource != "") {
		owner := sessionOwner{s.sessionID, s.NodeUUID, s.noticeSource}
		h.retiredOwners = appendRecent(h.retiredOwners, owner)
	}
}

// Pin the authenticated owner on the refusal itself. Retiring the session or
// evicting it from the bounded owner history must never transfer the notice.
func (e *RejectEvent) observeControlOwner(source, node string) {
	if e.Resolved || e.source == "" || e.source != source {
		return
	}
	if e.nodeHint != "" && e.nodeHint != node {
		e.source = "" // Conflicting identities cannot confirm this refusal.
		return
	}
	e.nodeHint = node
}

func (h *Hub) dataRejectNodeUUID(id string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if id == "" {
		return ""
	}
	for _, s := range h.sessions {
		if s.sessionID == id {
			return s.NodeUUID
		}
	}
	for _, owner := range h.retiredOwners {
		if owner.id == id {
			return owner.nodeUUID
		}
	}
	return ""
}

// Remember recovery on the refusal so stopping a healthy agent cannot revive it.
func (s *Session) resolveRejects(source string) {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if source == "" || h.sessions[s.NodeUUID] != s {
		return
	}
	for i := range h.rejects {
		e := &h.rejects[i]
		if e.source == source && (e.nodeHint == "" || e.nodeHint == s.NodeUUID) {
			e.Resolved = true
		}
	}
}
