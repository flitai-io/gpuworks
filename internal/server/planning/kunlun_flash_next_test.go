package planning

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A per-node card count alone cannot distinguish a single TP8 world from
// eight cards on every node of a larger world.
func TestFlashNextOAMPlacementContract(t *testing.T) {
	const path = "../../../build/inference-templates/kunlun-flash-next-tp8/model.yaml"
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var model struct {
		Specs []struct {
			Placement struct{ Resolver string }
		}
	}
	if err := yaml.Unmarshal([]byte(strings.ReplaceAll(string(raw), "@RUNNER@", "registry.example/fixture:test")), &model); err != nil || len(model.Specs) != 1 {
		t.Fatalf("read Flash-Next recipe: %v, specs=%d", err, len(model.Specs))
	}
	for _, tc := range []struct {
		name       string
		driver     string
		cards      int
		topology   parallelism.Spec
		wantReason string
	}{
		{"automatic TP8", "docker", 8, parallelism.Spec{}, ""},
		{"Kubernetes cannot request raw verbs devices", "kube", 8, parallelism.Spec{TP: 8}, "requires Docker"},
		{"runtime has not reported", "", 8, parallelism.Spec{TP: 8}, "waiting for the node to report"},
		{"explicit TP8", "docker", 8, parallelism.Spec{TP: 8}, ""},
		{"local PCIe test capacity", "docker", 2, parallelism.Spec{TP: 2}, "requires tensor parallelism of 8"},
		{"distributed TP8", "docker", 4, parallelism.Spec{TP: 8, NNodes: 2}, ""},
		{"eight on each of two hosts", "docker", 8, parallelism.Spec{TP: 8, NNodes: 2}, "four on each"},
		{"PP2 on one host", "docker", 8, parallelism.Spec{TP: 4, PP: 2}, "requires pipeline"},
		{"engine DP2 on one host", "docker", 8, parallelism.Spec{TP: 4, DP: 2}, "requires pipeline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := kunlunReviewRequest(t).Node
			node.RuntimeDriver = tc.driver
			node.GPUs = nil
			indexes := make([]int, tc.cards)
			for i := range indexes {
				indexes[i] = i
				node.GPUs = append(node.GPUs, store.GPU{Index: i, UUID: fmt.Sprint("oam-", i), Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotal: 96 << 30})
			}
			input := placementGPU(node, indexes, false, tc.topology)
			result, err := placement.Resolve(t.Context(), model.Specs[0].Placement.Resolver, input)
			got := result.Reason
			if err != nil || (tc.wantReason == "" && got != "") || !strings.Contains(got, tc.wantReason) {
				t.Fatalf("reason=%q, want %q, error=%v", got, tc.wantReason, err)
			}
		})
	}
}

func TestKunlunImportedSingleCardPlacement(t *testing.T) {
	for _, tc := range []struct {
		dir  string
		spec string
	}{
		{"kunlun-oam-qwen06", "bf16-vllm-kunlun-oam-qwen06-single-card"},
		{"kunlun-oam-trial", "bf16-vllm-kunlun-oam-qwen27-single-card"},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			pkg, err := inferencecatalog.LoadPackageDirectory("../../../build/inference-templates/" + tc.dir + "/catalog")
			if err != nil {
				t.Fatal(err)
			}
			specs := pkg.Catalog.Models[0].Specs
			i := slices.IndexFunc(specs, func(spec inferencecatalog.InferenceSpec) bool {
				return spec.Name == tc.spec
			})
			if i < 0 || specs[i].Placement == nil {
				t.Fatalf("missing imported placement for %q", tc.spec)
			}
			resolver := specs[i].Placement.Resolver
			node := kunlunReviewRequest(t).Node
			node.RuntimeDriver = "docker"
			node.GPUs = []store.GPU{{Index: 0, Name: "P800 OAM", Vendor: "kunlunxin", MemoryTotal: 96 << 30}}
			single := placementGPU(node, []int{0}, true, parallelism.Spec{})
			got, err := placement.Resolve(t.Context(), resolver, single)
			if err != nil || got.Reason != "" {
				t.Fatalf("one card on one node: %+v, %v", got, err)
			}
			distributed := placementGPU(node, []int{0}, true, parallelism.Spec{NNodes: 2, TP: 2})
			got, err = placement.Resolve(t.Context(), resolver, distributed)
			if err != nil || !strings.Contains(got.Reason, "on a single node") {
				t.Fatalf("one card on each of two nodes: %+v, %v", got, err)
			}
		})
	}
}

// Exercise the planner shared by deployment preview and workload creation with
// real template fields and simulated nodes. This does not start a container.
func TestKunlunTemplateLaunchSimulation(t *testing.T) {
	st, err := store.Open("file:kunlun-launch-simulation?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	for _, tc := range []struct {
		name, card, driver string
		lastCard           string
		cards              int
		pin                bool
		wantRefusal        string
	}{
		{"Flash-Next automatic", "P800 OAM", "docker", "", 8, false, ""},
		{"Flash-Next pinned", "P800 OAM", "docker", "", 8, true, ""},
		{"Flash-Next Kubernetes", "P800 OAM", "kube", "", 8, true, "requires Docker"},
		{"Flash-Next mixed cards", "P800 OAM", "docker", "P800 PCIe", 8, true, "P800 PCIe: no matching spec"},
		{"27B legacy PCIe", "P800 PCIe", "docker", "", 1, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "../../../build/inference-templates/kunlun-flash-next-tp8/model.yaml"
			if tc.cards == 1 {
				path = "../inferencecatalog/seed/catalog/models/qwen/qwen3.8-27b/model.yaml"
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var model inferencecatalog.InferenceModel
			image := "registry.example/team/runner@sha256:" + strings.Repeat("a", 64)
			if err := yaml.Unmarshal([]byte(strings.ReplaceAll(string(raw), "@RUNNER@", image)), &model); err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(model.Specs, func(spec inferencecatalog.InferenceSpec) bool {
				return spec.GPUs.Vendor == "kunlunxin"
			})
			if i < 0 {
				t.Fatal("template has no Kunlun spec")
			}
			spec := model.Specs[i]
			resolver, err := json.Marshal(spec.Placement)
			if err != nil {
				t.Fatal(err)
			}
			hardware, err := json.Marshal(spec.GPUs)
			if err != nil {
				t.Fatal(err)
			}
			req := kunlunReviewRequest(t)
			req.Selection = deploy.CatalogSelection{
				Image: spec.Image, Placement: resolver, GPUs: hardware,
				Entrypoint: spec.Entrypoint, ExtraArgs: spec.Args, Env: spec.Env,
				DockerArgs: spec.DockerArgs, WeightBytes: spec.WeightBytes,
			}
			req.Source.Image = spec.Image
			req.Node.RuntimeDriver = tc.driver
			req.Node.GPUs = nil
			req.APIPort = 30000
			for index := range tc.cards {
				card := tc.card
				if tc.lastCard != "" && index == tc.cards-1 {
					card = tc.lastCard
				}
				req.Node.GPUs = append(req.Node.GPUs, store.GPU{
					Index: index, UUID: fmt.Sprintf("kunlun-%d", index), Name: card,
					Vendor: "kunlunxin", ArchID: "kl3", MemoryTotal: 96 << 30,
				})
				if tc.pin {
					req.Placement.GPUIndexes = append(req.Placement.GPUIndexes, index)
				}
			}
			for _, preview := range []bool{true, false} {
				req.Preview = preview
				plan, refusal, err := PlanTemplateLaunch(t.Context(), st, storeNetworks(st), req.Node, req, req.Selection)
				if err != nil {
					t.Fatalf("preview=%t: %v", preview, err)
				}
				if tc.wantRefusal != "" {
					if refusal == nil || !strings.Contains(fmt.Sprint(refusal.Params), tc.wantRefusal) {
						t.Fatalf("preview=%t: refusal=%+v result=%+v", preview, refusal, plan.Output.Result)
					}
					continue
				}
				if refusal != nil || plan.Output.Result.Plan == nil || len(plan.Output.Result.Plan.GPUIndexes) != tc.cards {
					t.Fatalf("preview=%t: refusal=%+v result=%+v", preview, refusal, plan.Output.Result)
				}
				argv := " " + strings.Join(plan.Resolved.Argv, " ") + " "
				if !strings.Contains(argv, fmt.Sprintf(" --tensor-parallel-size %d ", tc.cards)) {
					t.Fatalf("preview=%t: unexpected argv %s", preview, argv)
				}
				if tc.cards == 8 {
					index := slices.Index(plan.Resolved.Argv, "--compilation-config")
					if index < 0 || index+1 >= len(plan.Resolved.Argv) {
						t.Fatalf("preview=%t: missing compilation config: %s", preview, argv)
					}
					var config struct {
						GraphMode string `json:"cudagraph_mode"`
					}
					if err := json.Unmarshal([]byte(plan.Resolved.Argv[index+1]), &config); err != nil || config.GraphMode != "FULL_AND_PIECEWISE" || slices.Contains(plan.Resolved.Argv, "--enforce-eager") {
						t.Fatalf("preview=%t: unexpected graph configuration: %s (error=%v)", preview, argv, err)
					}
				}
			}
			if tc.cards == 8 && tc.wantRefusal == "" {
				req.ExtraArgs = []string{"--tensor-parallel-size", "4", "--pipeline-parallel-size", "2"}
				for _, preview := range []bool{true, false} {
					req.Preview = preview
					_, refusal, err := PlanTemplateLaunch(t.Context(), st, storeNetworks(st), req.Node, req, req.Selection)
					if err == nil || !strings.Contains(err.Error(), "pipeline") || refusal != nil {
						t.Fatalf("preview=%t accepted same-card-count override: refusal=%+v err=%v", preview, refusal, err)
					}
				}
			}

		})
	}
}

func TestPlacementWithSharedAttentionGPUs(t *testing.T) {
	req := kunlunReviewRequest(t)
	req.Engine = deploy.EngineSGLang
	req.Quick = launchConfig(t, deploy.EngineSGLang)
	req.Node.GPUVendor = "nvidia"
	req.Node.GPUs = nil
	for i := range 4 {
		req.Node.GPUs = append(req.Node.GPUs, store.GPU{Index: i, Vendor: "nvidia", Name: "H100", ArchID: "sm_90", MemoryTotal: 80 << 30})
	}
	req.Placement.TP = 4
	req.Quick.DP = 2
	req.ExtraArgs = []string{"--enable-dp-attention"}
	rule := map[string]string{"language": "starlark", "resolver": "def resolve(gpu):\n    if gpu.tensor_parallel != 4 or gpu.data_parallel != 2: return reject('requires TP4/DP2')\n    return {}"}
	var err error
	req.Selection.Placement, err = json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("file:shared-attention?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	req.APIPort = 30000
	plan, err := PlanLaunch(t.Context(), st, storeNetworks(st), req)
	if err != nil || !plan.Output.Result.OK || plan.Output.Result.Plan == nil || len(plan.Output.Result.Plan.GPUIndexes) != 4 {
		t.Fatalf("shared attention: result=%+v, err=%v", plan.Output.Result, err)
	}
	if dp, _ := deploy.LaunchFlag(deploy.LaunchEngineArgs(req.Engine, plan.Resolved), "--dp-size"); dp != "2" {
		t.Fatalf("engine DP missing: %q", plan.Resolved.Argv)
	}
	req.ExtraArgs = nil
	ordinary, err := PlanLaunch(t.Context(), st, storeNetworks(st), req)
	if err != nil || ordinary.Output.Result.OK {
		t.Fatalf("four cards must refuse independent DP2: %+v %v", ordinary.Output.Result, err)
	}
}
