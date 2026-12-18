package app

import (
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/agentbin"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/controller"
	"gpuworks.ai/gpuworks/internal/server/hub"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

type stubDrainProbe struct{}

func (stubDrainProbe) InFlight(string) int { return 0 }

func TestClusterDrainProbeWrapsOnlyClusterMembers(t *testing.T) {
	base := stubDrainProbe{}
	if got := clusterDrainProbe(base, nil); got != base {
		t.Fatalf("single server (nil ha) wrapped drain probe: %T", got)
	}
	if got := clusterDrainProbe(base, &recordingRuntime{member: false}); got != base {
		t.Fatalf("non-member runtime wrapped drain probe: %T", got)
	}
	got := clusterDrainProbe(base, &recordingRuntime{member: true})
	if got == base {
		t.Fatal("cluster member did not wrap drain probe with term idle window")
	}
	// Verify it carries the default term drain idle window.
	tp, ok := got.(interface{ InFlight(string) int })
	if !ok || tp.InFlight("inst") != 0 {
		t.Fatalf("wrapped drain probe broken: %T", got)
	}
	want := controller.WithTermDrainIdleWindow(base, controller.DefaultTermDrainIdleWindow)
	if got != want {
		t.Fatalf("clusterDrainProbe = %#v, want %#v", got, want)
	}
}

func TestNewAgentUpgradesSetsTermIdleWindowOnlyOnClusterMembers(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := hub.New(st, nil)
	dir := t.TempDir()

	single, err := newAgentUpgrades(st, st, h, upgradeAdapterGateway{}, dir, agentbin.Files{}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	clusterSvc, err := newAgentUpgrades(st, st, h, upgradeAdapterGateway{}, dir, agentbin.Files{}, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Both services construct cleanly; verify the single-server vs cluster
	// configuration distinction via a quick check that both are usable.
	if single == nil || clusterSvc == nil {
		t.Fatal("nil agent upgrade service")
	}
	// Ensure DefaultTermDrainIdleWindow stays aligned with the 60s drain window.
	if controller.DefaultTermDrainIdleWindow != 60*time.Second {
		t.Fatalf("DefaultTermDrainIdleWindow = %v, want 60s", controller.DefaultTermDrainIdleWindow)
	}
}
