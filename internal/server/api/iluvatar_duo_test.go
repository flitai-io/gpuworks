package api

import (
	"maps"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const (
	iluvatarRegularGPUName = "^MR-V100( DUO)?$"
	iluvatarQuadGPUName    = "^MR-V100$"
	iluvatarCompatGPUName  = "^MR-V100 DUO$"
	iluvatarCompatModelID  = "qwen/qwen4-35b-a3b"
	iluvatarCompatProfile  = "w4a8-vllm-iluvatar-mr-v100-duo-tp2-shm"
)

// This is the compatibility contract for the importable package. A change to
// a YAML selector or resolver must not change the expected catalog in the test.
type iluvatarProfileExpectation struct {
	model, spec string
	cards       int
}

func (p iluvatarProfileExpectation) id() string { return p.model + "/" + p.spec }

func (p iluvatarProfileExpectation) selector() string {
	switch {
	case p.spec == iluvatarCompatProfile:
		return iluvatarCompatGPUName
	case p.cards == 4:
		return iluvatarQuadGPUName
	default:
		return iluvatarRegularGPUName
	}
}

var iluvatarExpectedProfiles = []iluvatarProfileExpectation{
	{"baai/bge-m3", "bf16-vllm-iluvatar-mr-v100", 1},
	{"baai/bge-reranker-v2-m3", "bf16-vllm-iluvatar-mr-v100", 1},
	{"baidu/ernie-4.5-21b-a3b-pt", "bf16-vllm-iluvatar-mr-v100-tp4", 4},
	{"deepseek-ai/deepseek-v2-lite-chat", "bf16-vllm-iluvatar-mr-v100-tp2", 2},
	{"google/gemma-3-27b-it", "bf16-vllm-iluvatar-mr-v100-tp4", 4},
	{"google/gemma-3-4b-it", "bf16-vllm-iluvatar-mr-v100", 1},
	{"meta-llama/llama-3.1-8b-instruct", "bf16-vllm-iluvatar-mr-v100-tp1", 1},
	{"meta-llama/llama-3.1-8b-instruct", "bf16-vllm-iluvatar-mr-v100-tp2", 2},
	{"meta-llama/llama-3.2-3b-instruct", "bf16-vllm-iluvatar-mr-v100", 1},
	{"paddlepaddle/paddleocr-vl", "bf16-vllm-iluvatar-mr-v100", 1},
	{"paddlepaddle/paddleocr-vl-1.6", "bf16-vllm-iluvatar-mr-v100", 1},
	{"qwen/qwen3-0.6b", "bf16-vllm-iluvatar-mr-v100", 1},
	{"qwen/qwen3-1.7b", "bf16-vllm-iluvatar-mr-v100", 1},
	{"qwen/qwen3-14b", "bf16-vllm-iluvatar-mr-v100-tp2", 2},
	{"qwen/qwen3-30b-a3b", "bf16-vllm-iluvatar-mr-v100-tp4", 4},
	{"qwen/qwen3-32b", "bf16-vllm-iluvatar-mr-v100-tp4", 4},
	{"qwen/qwen3-4b", "bf16-vllm-iluvatar-mr-v100", 1},
	{"qwen/qwen3-8b", "bf16-vllm-iluvatar-mr-v100", 1},
	{"qwen/qwen3-8b", "bf16-vllm-iluvatar-mr-v100-tp2", 2},
	{"qwen/qwen3-coder-30b-a3b-instruct", "bf16-vllm-iluvatar-mr-v100-tp4", 4},
	{"qwen/qwen3-vl-4b-instruct", "bf16-vllm-iluvatar-mr-v100", 1},
	{"qwen/qwen3-vl-8b-instruct", "bf16-vllm-iluvatar-mr-v100", 1},
	{"qwen/qwen3.8-27b", "bf16-vllm-iluvatar-mr-v100-tp2", 2},
	{"qwen/qwen3.8-27b", "bf16-vllm-iluvatar-mr-v100-tp4", 4},
	{"qwen/qwen4-35b-a3b", "bf16-vllm-iluvatar-mr-v100-tp4", 4},
	{"qwen/qwen4-35b-a3b", "fp8-vllm-iluvatar-mr-v100-tp4", 4},
	{"qwen/qwen4-35b-a3b", iluvatarCompatProfile, 2},
	{"qwen/qwen4-35b-a3b", "w4a8-vllm-iluvatar-mr-v100-tp2", 2},
	{"qwen/qwen4-35b-a3b", "w4a8-vllm-iluvatar-mr-v100-tp4", 4},
	{"zai-org/glm-4-9b-hf", "bf16-vllm-iluvatar-mr-v100", 1},
	{"zai-org/glm-4.7-flash", "bf16-vllm-iluvatar-mr-v100-tp4", 4},
}

// Use the UI's filter on the stored rows. In particular, the DUO fallback
// must never be offered to the original MR-V100 or to a similarly named GPU.
func checkIluvatarImportedCatalogFilters(t *testing.T, after map[string]*store.InferenceModel, pkg inferencecatalog.Package) {
	t.Helper()
	models := make([]store.InferenceModel, 0, len(pkg.Catalog.Models))
	for _, model := range pkg.Catalog.Models {
		models = append(models, *after[model.ModelID])
	}
	var regular, duo []string
	for _, p := range iluvatarExpectedProfiles {
		if p.spec != iluvatarCompatProfile {
			regular = append(regular, p.id())
		}
		if p.cards != 4 {
			duo = append(duo, p.id())
		}
	}
	for _, tc := range []struct {
		vendor, gpu string
		want        []string
	}{
		{"iluvatar", "MR-V100", regular}, {"iluvatar", "MR-V100 DUO", duo},
		{"iluvatar", "MR-V50", nil}, {"iluvatar", "MR-V100 DUO PRO", nil},
		{"nvidia", "MR-V100", nil}, {"nvidia", "MR-V100 DUO", nil},
		{"kunlunxin", "P800 PCIe", nil}, {"ascend", "910B", nil},
	} {
		filter := deployment.TemplateFilter{GPU: tc.gpu, Vendor: tc.vendor, Source: "user"}
		matched, err := filter.Apply(models)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range matched {
			for _, spec := range m.Specs {
				got = append(got, m.ModelID+"/"+spec.Name)
			}
		}
		slices.Sort(got)
		slices.Sort(tc.want)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%s/%s profiles = %v, want %v", tc.vendor, tc.gpu, got, tc.want)
		}
	}
}

func checkIluvatarLaunchEnv(t *testing.T, launch deploy.ResolvedLaunch, compat bool) {
	t.Helper()
	for _, key := range []string{"VLLM_FORCE_NCCL_COMM", "VLLM_ILU_FORCE_NCCL_COMM", "NCCL_P2P_DISABLE"} {
		value, present := launch.Env[key]
		want := compat && key != "VLLM_FORCE_NCCL_COMM"
		if present != want || (want && value != "1") {
			t.Fatalf("%s=%q present=%v, want enabled=%v", key, value, present, want)
		}
	}
}

func checkIluvatarDuoCompatProfile(t *testing.T, regular, compat *inferencecatalog.InferenceSpec) {
	t.Helper()
	if !reflect.DeepEqual(regular.Weights, compat.Weights) || regular.WeightBytes != compat.WeightBytes || regular.RuntimeWeightBytes != compat.RuntimeWeightBytes {
		t.Fatal("DUO fallback changed the local W4A8 checkpoint")
	}
	normal := resolveIluvatarLaunch(t, regular, 2)
	fallback := resolveIluvatarLaunch(t, compat, 2)
	if regular.Image != compat.Image || !slices.Equal(regular.Entrypoint, compat.Entrypoint) || !slices.Equal(regular.Args, compat.Args) || !slices.Equal(normal.Argv, fallback.Argv) {
		t.Fatal("DUO fallback changed the image or command")
	}
	want := maps.Clone(normal.Env)
	want["VLLM_ILU_FORCE_NCCL_COMM"] = "1"
	want["NCCL_P2P_DISABLE"] = "1"
	if !maps.Equal(want, fallback.Env) {
		t.Fatal("DUO fallback must change only the two communication variables")
	}
}

func checkIluvatarPackageProfilesOnNodes(t *testing.T, st *store.Store, node *store.Node, pkg inferencecatalog.Package) {
	t.Helper()
	if len(pkg.Catalog.Models) != 24 || pkg.Manifest.Specs != 31 {
		t.Fatalf("unexpected manifest: %+v", pkg.Manifest)
	}
	total := 0
	for _, model := range pkg.Catalog.Models {
		if model.Source != "user" || len(model.Specs) == 0 {
			t.Fatalf("%s has no user profiles", model.ModelID)
		}
		total += len(model.Specs)
	}
	if total != len(iluvatarExpectedProfiles) {
		t.Fatalf("package has %d profiles, want %d", total, len(iluvatarExpectedProfiles))
	}
	duoNode := *node
	duoNode.GPUs = slices.Clone(node.GPUs[:2])
	for index := range duoNode.GPUs {
		duoNode.GPUs[index].Name = "MR-V100 DUO"
		duoNode.GPUs[index].ArchID = "MR-V100 DUO"
	}
	counts := map[int]int{}
	for _, expected := range iluvatarExpectedProfiles {
		counts[expected.cards]++
		t.Run(expected.id(), func(t *testing.T) {
			model := iluvatarModel(t, pkg, expected.model)
			spec := iluvatarSpec(t, model, expected.spec)
			if spec.GPUs.Vendor != "iluvatar" || spec.GPUs.Name != expected.selector() {
				t.Fatalf("gpus = %+v, want iluvatar %q", spec.GPUs, expected.selector())
			}
			if spec.Placement == nil || spec.API == nil || len(spec.API.Operations) != 1 || spec.API.HealthEndpoint != "/health" {
				t.Fatal("missing placement or API")
			}
			op := spec.API.Operations[0]
			_, pooling := iluvatarRetrieval[model.ModelID]
			if !pooling && model.ModelID != "zai-org/glm-4-9b-hf" && (op.Type != "openai.chat" || op.Endpoint != "/v1/chat/completions" || op.Mode != "stream") {
				t.Fatalf("unexpected chat operation %+v", op)
			}
			checkIluvatarRejectedPlacements(t, spec.Placement.Resolver, expected.cards)
			compat := expected.spec == iluvatarCompatProfile
			checkIluvatarAdmission(t, st, node, *model, *spec, expected.cards, !compat)
			checkIluvatarAdmission(t, st, &duoNode, *model, *spec, expected.cards, expected.cards != 4)
			launch := resolveIluvatarLaunch(t, spec, expected.cards)
			checkIluvatarLaunchEnv(t, launch, compat)
			requireIluvatarFlag(t, launch, "--tensor-parallel-size", strconv.Itoa(expected.cards))
			if launch.Env["LD_LIBRARY_PATH"] != iluvatarLibraryPath || launch.Env["LIBRARY_PATH"] != iluvatarBuildPath {
				t.Fatalf("unexpected CoreX search path: %v", launch.Env)
			}
			for _, key := range []string{"CUDA_VISIBLE_DEVICES", "IX_VISIBLE_DEVICES"} {
				if _, exists := launch.Env[key]; exists {
					t.Fatalf("profile overrides %s", key)
				}
			}
			want := iluvatarPrimaryImage
			if model.ModelID == iluvatarCompatModelID {
				want = iluvatarQwen4Image
			}
			if spec.Image != want || spec.WeightBytes <= 0 || len(spec.Weights.Sources) == 0 {
				t.Fatal("unexpected image or missing weights")
			}
		})
	}
	if !maps.Equal(counts, map[int]int{1: 14, 2: 7, 4: 10}) {
		t.Fatalf("profile counts by GPU count = %v", counts)
	}
}
