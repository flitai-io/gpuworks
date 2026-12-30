package hub

import (
	"encoding/json"

	"gpuworks.ai/gpuworks/internal/proto"
)

func (s *Session) currentCaps() []string {
	if p := s.capsPtr.Load(); p != nil {
		return *p
	}
	return s.caps
}

func (s *Session) setCaps(caps []string) {
	cp := make([]string, len(caps))
	copy(cp, caps)
	s.capsPtr.Store(&cp)
}

func (s *Session) handleCapsUpdate(raw json.RawMessage) {
	var upd proto.CapsUpdate
	if err := json.Unmarshal(raw, &upd); err != nil {
		s.hub.log.Warn("bad caps update", "node", s.NodeUUID, "err", err)
		return
	}
	s.setCaps(upd.Caps)
	if s.hub != nil && s.hub.store != nil && s.hub.store.Bus != nil && s.NodeUUID != "" {
		s.hub.store.Bus.PublishChange("node", s.NodeUUID, "")
	}
}

// Caps returns the capabilities the agent advertised, as a copy so callers
// cannot mutate session state.
func (s *Session) Caps() []string {
	cur := s.currentCaps()
	if len(cur) == 0 {
		return nil
	}
	out := make([]string, len(cur))
	copy(out, cur)
	return out
}

// HasCap reports whether the agent advertised a capability.
func (s *Session) HasCap(name string) bool {
	for _, c := range s.currentCaps() {
		if c == name {
			return true
		}
	}
	return false
}

// ResourceLimitsUnavailable is why a connected node's agent cannot enforce
// container limits (a proto.ErrorResourceLimits* code); empty when it can,
// when it predates saying so, or when the node is not connected.
func (h *Hub) ResourceLimitsUnavailable(nodeUUID string) string {
	s := h.session(nodeUUID)
	if s == nil {
		return ""
	}
	return s.resourceLimitsUnavailable
}
