package engine

import (
	"slices"
	"testing"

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
