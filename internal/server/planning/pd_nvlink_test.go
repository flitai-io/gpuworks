package planning

import (
	"fmt"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestNVLinkPlacementOnlyAcceptsAConnectedSet(t *testing.T) {
	node := pdNode("host", store.NodeStateOnline, "H20", "H20", "H20")
	for i := range node.GPUs {
		node.GPUs[i].UUID = fmt.Sprintf("GPU-%d", i)
	}
	mode, _ := pdmode.Lookup("sglang-nvidia-mooncake-nvlink")
	for _, tc := range []struct {
		name, topology string
		d              []int
		ok             bool
	}{
		{"linked", `{"NVLinkCliques":[[0,1],[2]]}`, []int{1}, true},
		{"pcie", `{"NVLinkCliques":[[0,1],[2]]}`, []int{2}, false},
		{"unpinned can leave clique", `{"NVLinkCliques":[[0,1],[2]]}`, nil, false},
		{"unpinned needs a resolved grant", `{"NVLinkCliques":[[0,1,2]]}`, nil, false},
		{"unknown", "", []int{1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &PDPlacement{Mode: mode.Name, Roles: map[string]PDRole{
				"prefill": {Units: []PDUnit{{NodeUUID: "host", GPUIndexes: []int{0}}}},
				"decode":  {Units: []PDUnit{{NodeUUID: "host", GPUIndexes: tc.d}}},
			}}
			node.TopoJSON = tc.topology
			_, err := ValidatePDNodes(p, mode, map[string]*store.Node{"host": node}, true)
			if (tc.ok && err != nil) || (!tc.ok && productCode(err) != messages.ErrorPDNVLinkRequired) {
				t.Fatal(err)
			}
		})
	}
}

func TestNVLinkResolvesOnlyFreePeersInTheSameClique(t *testing.T) {
	node := pdNode("host", store.NodeStateOnline, "H20", "H20", "H20", "H20")
	node.TopoJSON = `{"NVLinkCliques":[[0,1],[2,3]]}`
	for i := range node.GPUs {
		node.GPUs[i].UUID = fmt.Sprintf("GPU-%d", i)
	}
	node.GPUs[1].SchedulingStopped = true
	p := &PDPlacement{Mode: "sglang-nvidia-mooncake-nvlink", Roles: map[string]PDRole{
		"prefill": {TP: 1, Units: []PDUnit{{NodeUUID: "host"}}}, "decode": {TP: 1, Units: []PDUnit{{NodeUUID: "host"}}}}}
	held := map[int]GPUAllocation{2: {Instances: []store.Instance{{}}}}
	if err := p.PinNVLinkUnits(node, held); productCode(err) != messages.ErrorPDNVLinkOccupied || len(p.NVLinkIndexes()) != 0 {
		t.Fatalf("busy clique must be distinguished from missing links without pinning: %v", err)
	}
	if err := p.PinNVLinkUnits(node, nil); err != nil {
		t.Fatal("could not allocate a free clique")
	}
	got := p.NVLinkIndexes()
	if len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("allocated %v", got)
	}
}
