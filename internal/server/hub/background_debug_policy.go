package hub

import (
	"context"
	"errors"

	"gpuworks.ai/gpuworks/internal/proto"
)

// SetDebugPolicySource installs the local member's current policy before
// the hub accepts sessions.
func (h *Hub) SetDebugPolicySource(read func() (proto.AgentDebugPolicy, bool)) { h.debugPolicy = read }

func (h *Hub) PushDebugPolicy() {
	h.mu.RLock()
	sessions := make([]*Session, 0, len(h.sessions))
	for _, s := range h.sessions {
		sessions = append(sessions, s)
	}
	h.mu.RUnlock()
	for _, s := range sessions {
		s.requestDebugPolicy()
	}
}

func (s *Session) requestDebugPolicy() {
	if s.hub.debugPolicy == nil || !s.HasCap(proto.CapRollingDebug) {
		return
	}
	s.request(&s.debugPolicySync, func() error {
		p, known := s.hub.debugPolicy()
		if !known {
			return nil
		}
		_, err := s.Call(context.Background(), proto.RPCAgentDebugPolicy, p)
		if errors.Is(err, proto.ErrRPCUnknownMethod) {
			return nil
		}
		return err
	}, "background debug policy")
}
