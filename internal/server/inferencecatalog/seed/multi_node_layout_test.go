package seed

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

// multiNodeWithoutFixedCount are the specs that run on any number of nodes
// from two up, so they have no layout to open the deployment form with.
var multiNodeWithoutFixedCount = map[string]bool{
	"deepseek-ai/deepseek-v4.1-flash-1017/fp4-deepinfer-nvidia-blackwell-ep-multinode": true,
}

// A spec whose launch names a variable only a multi-node launch has must say
// how many nodes it takes (multi_node), or the deployment form plans it on one
// node and the launch fails on the variable. Its placement rule refuses the
// other node counts, so the answer names the node count instead.
func TestMultiNodeSpecsStateTheirNodeCount(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			if strings.TrimSpace(spec.PDMode) != "" || !needsSeveralNodes(spec) {
				continue
			}
			checked++
			where := model.ModelID + "/" + spec.Name
			minimum := 2
			if layout := spec.MultiNode.Effective(); layout != nil {
				minimum = layout.Nodes
			} else if !multiNodeWithoutFixedCount[where] {
				t.Errorf("%s uses a multi-node launch variable but declares no multi_node", where)
				continue
			}
			if spec.Placement == nil || strings.TrimSpace(spec.Placement.Resolver) == "" {
				// The spec has no measured memory contract to accept with.
				if spec.Name != tensorfoldGB10Spec {
					t.Errorf("%s has no placement rule to refuse one node with", where)
				}
				continue
			}
			for nodes, accepted := range map[int]bool{1: false, minimum: true} {
				if got, reasons := acceptsNodes(t, spec, nodes); got != accepted {
					t.Errorf("%s on %d nodes: accepted = %v, want %v (%s)", where, nodes, got, accepted, reasons)
				} else if !accepted && !strings.Contains(reasons, "nodes") {
					t.Errorf("%s on %d nodes is refused without naming the node count: %s", where, nodes, reasons)
				}
			}
			if layout := spec.MultiNode.Effective(); layout != nil {
				if got, _ := acceptsNodes(t, spec, layout.Nodes+1); got {
					t.Errorf("%s accepts %d nodes, but its layout is %d", where, layout.Nodes+1, layout.Nodes)
				}
			}
		}
	}
	if checked < 12 {
		t.Fatalf("checked %d specs; the multi-node specs are no longer recognized", checked)
	}
}

// needsSeveralNodes reports whether the launch names a variable that has a
// value only when the launch spans nodes (deploy's launchVariables).
// NODE_RANK is not one: a single node has rank 0.
func needsSeveralNodes(spec inferencecatalog.InferenceSpec) bool {
	values := append(append(append([]string(nil), spec.Args...), spec.Entrypoint...), spec.PreStartArgv...)
	values = append(values, spec.PreStartScript, spec.ManualCommand)
	for _, value := range spec.Env {
		values = append(values, value)
	}
	for _, name := range placement.References(values...) {
		switch placement.Canonical(name) {
		case placement.VarMasterAddr, placement.VarMasterPort, placement.VarNodeAddr, placement.VarPeersFile:
			return true
		}
	}
	return false
}

// acceptsNodes reports whether the rule accepts some card count per node on
// this many nodes, and what it says to the counts it refuses.
func acceptsNodes(t *testing.T, spec inferencecatalog.InferenceSpec, nodes int) (bool, string) {
	t.Helper()
	var reasons []string
	for _, cards := range placementGPUCounts {
		gpu := placement.GPU{Count: cards, NNodes: nodes, Vendor: spec.GPUs.Vendor, MinMemoryGiB: 192}
		for index := range cards {
			gpu.Indexes = append(gpu.Indexes, index)
			gpu.Names = append(gpu.Names, spec.GPUs.Name)
			gpu.MemoriesGiB = append(gpu.MemoriesGiB, 192)
		}
		result, err := placement.Resolve(t.Context(), spec.Placement.Resolver, gpu)
		if err != nil {
			t.Fatal(err)
		}
		if result.Reason == "" {
			return true, ""
		}
		reasons = append(reasons, result.Reason)
	}
	return false, strings.Join(reasons, "; ")
}
