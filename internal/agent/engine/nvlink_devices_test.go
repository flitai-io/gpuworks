package engine

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestNVLinkDeviceSelectionUsesHardwareIdentity(t *testing.T) {
	cards := []proto.GPUInfo{{Index: 3, UUID: "GPU-A", PCIeBDF: "0000:01:00.0"}, {Index: 0, UUID: "GPU-B", PCIeBDF: "0000:02:00.0"}, {Index: 1, UUID: "GPU-C", PCIeBDF: "0000:03:00.0"}}
	group := []string{"pci:0000:01:00.0", "pci:0000:02:00.0"}
	got, visible, err := nvlinkDeviceSelection(cards, group, group[1:])
	if err != nil || !slices.Equal(got, []int{3, 0}) || !slices.Equal(visible, []string{"GPU-B"}) {
		t.Fatalf("grant %v compute %v err %v", got, visible, err)
	}
	for _, role := range [][]string{nil, {"pci:0000:03:00.0"}, {group[0], group[0]}} {
		if _, _, err := nvlinkDeviceSelection(cards, group, role); err == nil {
			t.Fatalf("accepted role %v", role)
		}
	}
	if _, _, err := nvlinkDeviceSelection(cards[:1], group, group[:1]); err == nil {
		t.Fatal("accepted missing peer")
	}
}

func TestNVLinkRejectsExternalLeasesAndUnverifiedRuntimes(t *testing.T) {
	leaser := &fakeLeaser{}
	e, _ := leaseEngine(t, leaser, true, t4(0, "0000:00:07.0"))
	spec := leaseSpec()
	spec.NVLinkCards = spec.GPUIdents
	if _, err := e.leaseCards(t.Context(), &spec); err == nil || len(leaser.asked) > 0 {
		t.Fatalf("external lease was attempted: %v", err)
	}
	for _, name := range []string{"nerdctl", "udocker"} {
		if err := e.injectInstanceDevices(t.Context(), &runtime.WorkloadSpec{}, spec, runtime.TargetNamed(name)); err == nil {
			t.Fatalf("accepted %s for NVLink", name)
		}
	}
}
