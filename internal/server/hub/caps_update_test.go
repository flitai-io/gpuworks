package hub

import (
	"encoding/json"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestSessionCapsUpdateRefreshesLiveNodeCaps(t *testing.T) {
	s := &Session{hub: &Hub{}}
	s.setCaps([]string{proto.CapWebterm, proto.CapWebtermPolicy, proto.CapWebtermHost, proto.CapWebtermContainer})
	if !s.HasCap(proto.CapWebtermHost) || !s.HasCap(proto.CapWebtermContainer) {
		t.Fatalf("initial caps missing expected bits: %v", s.Caps())
	}

	raw, err := json.Marshal(proto.CapsUpdate{
		Caps: []string{proto.CapWebterm, proto.CapWebtermPolicy, proto.CapWebtermContainer},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.handleCapsUpdate(raw)

	got := s.Caps()
	if slices.Contains(got, proto.CapWebtermHost) {
		t.Fatalf("expected CapWebtermHost to be removed after TCapsUpdate, got %v", got)
	}
	if !slices.Contains(got, proto.CapWebtermContainer) || !slices.Contains(got, proto.CapWebtermPolicy) {
		t.Fatalf("expected remaining caps intact, got %v", got)
	}
}
