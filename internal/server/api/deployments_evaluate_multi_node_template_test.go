package api

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/seed"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// The two-node DGX Spark template reads ${GPUWORKS_PEERS_FILE}, which a launch
// on one node does not have. Planned on one node it says how many nodes it
// needs, not which variable is missing; on two nodes it is accepted.
func TestEvaluateMultiNodeTemplateOnOneNodeNamesTheNodeCount(t *testing.T) {
	const modelID, specName = "deepseek-ai/deepseek-v4.1-flash-1214", "exl3-tensorfold-nvidia-gb10-tp2"
	st, err := store.Open(memdb.DSN(t, "evaluate_multi_node_template"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	catalog, err := seed.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(catalog.Models, func(model inferencecatalog.InferenceModel) bool { return model.ModelID == modelID })
	if index < 0 {
		t.Fatalf("built-in catalog has no model %s", modelID)
	}
	rows, err := inferencecatalog.ToFlatStoreModels(inferencecatalog.FlatCatalog{Models: catalog.Models[index : index+1]})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReconcileInferenceCatalog(rows); err != nil {
		t.Fatal(err)
	}
	template, err := st.InferenceModelByModelID(modelID)
	if err != nil {
		t.Fatal(err)
	}
	specIndex := slices.IndexFunc(template.Specs, func(spec store.InferenceSpecRow) bool { return spec.Name == specName })
	if specIndex < 0 {
		t.Fatalf("%s has no spec %s", modelID, specName)
	}
	for i, uuid := range []string{"spark-150", "spark-151"} {
		launchConfigNode(t, st, uuid)
		status := nodeStatusTwoGPUs(uuid, i)
		status.Sys.Arch = "arm64"
		status.GPUs = []proto.GPUInfo{{Index: 0, Vendor: "nvidia", Name: "NVIDIA GB10", ArchID: "sm_121", ComputeCapability: "12.1", MemoryTotalBytes: 122 << 30, Healthy: true}}
		if err := st.UpdateNodeStatus(uuid, status); err != nil {
			t.Fatal(err)
		}
	}
	h := &apiHandlers{d: Deps{Store: st}}
	draft := fmt.Sprintf(`"template_id":%d,"template_spec_source":%q,"template_spec_name":%q,"engine":"callable","target_vendor":"nvidia"`,
		template.ID, template.Specs[specIndex].Source, specName)

	for _, node := range []string{`"placement_mode":"auto"`, `"placement_mode":"manual","node_uuid":"spark-150"`} {
		wire := evaluateWire(t, h, "{"+draft+`,"nnodes":1,`+node+"}")
		var answer strings.Builder
		for _, value := range wire {
			answer.Write(value)
		}
		if string(wire["ok"]) != "false" || !strings.Contains(answer.String(), "this recipe requires two DGX Spark nodes") {
			t.Errorf("%s: ok = %s, eligible = %s, candidates = %s, errors = %s; want the node count named", node, wire["ok"], wire["eligible_nodes"], wire["candidates"], wire["errors"])
		}
		if strings.Contains(answer.String(), "is unresolved") {
			t.Errorf("%s: the answer names an unresolved variable: candidates = %s, errors = %s", node, wire["candidates"], wire["errors"])
		}
	}

	wire := evaluateWire(t, h, "{"+draft+`,"nnodes":2,"node_uuids":["spark-150","spark-151"],"placement":{"tp":2,"pp":1}}`)
	if string(wire["ok"]) != "true" || len(wire["errors"]) != 0 {
		t.Fatalf("two nodes: ok = %s, errors = %s, rank_commands = %s, plan = %s", wire["ok"], wire["errors"], wire["rank_commands"], wire["plan"])
	}
	if ranks := string(wire["rank_commands"]); !strings.Contains(ranks, proto.PeersFileMountPath) {
		t.Fatalf("the ranks do not read the peers file: %s", ranks)
	}
	// The engine takes its degree from the node count: the layout the template
	// states launches exactly what a group with no stated degree launches.
	unstated := evaluateWire(t, h, "{"+draft+`,"nnodes":2,"node_uuids":["spark-150","spark-151"]}`)
	if string(unstated["ok"]) != "true" || string(unstated["rank_commands"]) != string(wire["rank_commands"]) {
		t.Fatalf("no stated degree: ok = %s, rank_commands =\n%s\nwant\n%s", unstated["ok"], unstated["rank_commands"], wire["rank_commands"])
	}
	// What the form sends once the template has set its layout: the platform
	// picks the nodes.
	auto := evaluateWire(t, h, "{"+draft+`,"nnodes":2,"placement_mode":"auto","placement":{"tp":2,"pp":1}}`)
	if string(auto["ok"]) != "true" || len(auto["errors"]) != 0 {
		t.Fatalf("automatic group: ok = %s, errors = %s", auto["ok"], auto["errors"])
	}
}
