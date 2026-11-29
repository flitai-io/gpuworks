package portal

import (
	"gpuworks.ai/cloud-agent/internal/store"
	"testing"
)

func TestHermesCatalogReportsActualContextCompatibility(t *testing.T) {
	model := store.ModelSnapshot{Model: "Qwen3-8B", Ready: true, ContextWindow: 16384, MaxOutputTokens: 4096}
	for _, tc := range []struct {
		compat bool
		window int
		ready  bool
		want   bool
	}{
		{false, 16384, true, false}, {true, 16384, true, true}, {true, 8192, true, false},
		{false, 64000, true, true}, {true, 16384, false, false},
	} {
		s := &Server{HermesSmallContext: tc.compat}
		model.ContextWindow = tc.window
		model.Ready = tc.ready
		available, _ := s.agentModelAvailability("hermes", model)
		if available != tc.want || model.ContextWindow != tc.window {
			t.Fatal("catalog hid actual Hermes context requirements", tc.window, tc.compat)
		}
	}
}
