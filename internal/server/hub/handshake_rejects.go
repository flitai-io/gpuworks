package hub

import (
	"crypto/sha256"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/usagereport"
)

// The hello's process ID survives a credential change. A host UUID and
// its state-specific models directory can also identify the installation
// across a restart. Never use a peer address or a token prefix as an ID.
type rejectSource struct {
	process      string
	installation [sha256.Size]byte
	dataSession  [sha256.Size]byte
}

func controlRejectSource(hello proto.Hello) rejectSource {
	var src rejectSource
	if id := strings.TrimSpace(hello.InstanceID); len(id) <= maxInstanceIDLen {
		src.process = id
	}
	if host := proto.NormalizeHostSystemUUID(hello.HostSystemUUID); host != "" && hello.OwnModelsDir != "" {
		src.installation = sha256.Sum256([]byte(host + "\x00" + hello.OwnModelsDir))
	}
	return src
}

func dataRejectSource(id string) rejectSource {
	if id == "" {
		return rejectSource{}
	}
	return rejectSource{dataSession: sha256.Sum256([]byte(id))}
}

func (s rejectSource) matches(other rejectSource) bool {
	return (s.process != "" && s.process == other.process) ||
		(s.installation != [sha256.Size]byte{} && s.installation == other.installation) ||
		(s.dataSession != [sha256.Size]byte{} && s.dataSession == other.dataSession)
}

// RejectEvent is a bounded, process-local record of a failed agent handshake.
// It deliberately contains only a token prefix so the diagnostic endpoint can
// help operators find a typo without turning the server into a credential log.
type RejectEvent struct {
	TokenPrefix string    `json:"token_prefix"`
	Reason      string    `json:"reason"`
	Remote      string    `json:"remote"`
	Resolved    bool      `json:"resolved,omitempty"`
	At          time.Time `json:"at"`
	source      rejectSource
}

func (h *Hub) recordReject(token, reason, remote string, source rejectSource) {
	token = strings.TrimSpace(token)
	if len(token) > 8 {
		token = token[:8]
	}
	e := RejectEvent{TokenPrefix: token, Reason: strings.TrimSpace(reason), Remote: strings.TrimSpace(remote), source: source, At: time.Now().UTC()}
	h.usage.Inc(usagereport.KindProtocol, e.Reason)
	h.rejectMu.Lock()
	defer h.rejectMu.Unlock()
	if len(h.rejects) >= 64 {
		copy(h.rejects, h.rejects[1:])
		h.rejects = h.rejects[:63]
	}
	h.rejects = append(h.rejects, e)
}

// RecentRejects returns newest-first handshake rejection diagnostics.
func (h *Hub) RecentRejects() []RejectEvent {
	h.rejectMu.Lock()
	defer h.rejectMu.Unlock()
	out := make([]RejectEvent, len(h.rejects))
	for i := range h.rejects {
		out[len(h.rejects)-1-i] = h.rejects[i]
	}
	return out
}

// Keep the diagnostic history. Only a successful formal handshake resolves a
// credential refusal, so a smoke test cannot hide a still disconnected agent.
func (h *Hub) resolveCredentialRejects(source rejectSource) {
	if source == (rejectSource{}) {
		return
	}
	h.rejectMu.Lock()
	defer h.rejectMu.Unlock()
	for i := range h.rejects {
		e := &h.rejects[i]
		if e.Reason == proto.RejectBadToken && source.matches(e.source) {
			e.Resolved = true
		}
	}
}
