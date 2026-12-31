package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

const (
	iluvatarPrimaryImage = "registry.iluvatar.com.cn:10443/release/vllm@sha256:7efd5d69061dfa8462c6578e95e5706c4e90097fedee888dc927d389c9ca66fa"
	iluvatarQwen4Image   = "dev-community-acr-registry.cn-shanghai.cr.aliyuncs.com/dev-community/vllm-iluvatar@sha256:14f35bd3a4c85b2972c22c3be98c5d6a809cc9a75b160993f11d70c8e30a2022"
	iluvatarLibraryPath  = "/usr/local/corex/lib64:/usr/local/openmpi/lib:/usr/local/lib"
	iluvatarBuildPath    = "/usr/local/corex/lib64"
)

func loadIluvatarPackage(t *testing.T) (string, inferencecatalog.Package) {
	t.Helper()
	root := filepath.Join("..", "..", "..", "build", "inference-templates", "iluvatar-mr-v100")
	pkg, err := inferencecatalog.LoadPackageDirectory(filepath.Join(root, "catalog"))
	if err != nil {
		t.Fatal(err)
	}
	return root, pkg
}

func iluvatarModel(t *testing.T, pkg inferencecatalog.Package, modelID string) *inferencecatalog.InferenceModel {
	t.Helper()
	for index := range pkg.Catalog.Models {
		if pkg.Catalog.Models[index].ModelID == modelID {
			return &pkg.Catalog.Models[index]
		}
	}
	t.Fatalf("model %s is missing from the package", modelID)
	return nil
}

func iluvatarSpec(t *testing.T, model *inferencecatalog.InferenceModel, name string) *inferencecatalog.InferenceSpec {
	t.Helper()
	for index := range model.Specs {
		if model.Specs[index].Name == name {
			return &model.Specs[index]
		}
	}
	t.Fatalf("profile %s/%s is missing", model.ModelID, name)
	return nil
}

func resolveIluvatarLaunch(t *testing.T, spec *inferencecatalog.InferenceSpec, gpus int) deploy.ResolvedLaunch {
	t.Helper()
	placementResult, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{Count: gpus, MinMemoryGiB: 32, NNodes: 1})
	if err != nil || placementResult.Reason != "" {
		t.Fatalf("placement %s with %d GPUs: %+v %v", spec.Name, gpus, placementResult, err)
	}
	if gpus > 1 && placementResult.Variables[placement.VarTPSize] != int64(gpus) {
		t.Fatalf("resolver did not set TP for %d cards: %v", gpus, placementResult.Variables)
	}
	engine, err := deploy.SelectEngine(spec.Engine)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
		Engine:             engine,
		Image:              spec.Image,
		Entrypoint:         spec.Entrypoint,
		APIContract:        spec.API,
		PlacementVariables: placement.RuntimeVariables(placementResult, gpus, gpus, "/model"),
		Params: deploy.Params{
			Vendor: spec.GPUs.Vendor, ModelPath: "/model", APIPort: 31417,
			AssignedGPUs: gpus, TensorParallel: gpus, PipelineParallel: 1, NNodes: 1,
			TemplateArgs: spec.Args, TemplateEnv: spec.Env,
		},
	})
	if err != nil {
		t.Fatalf("resolve launch %s: %v", spec.Name, err)
	}
	return launch
}

func requireIluvatarFlag(t *testing.T, launch deploy.ResolvedLaunch, flag, want string) {
	t.Helper()
	if got, ok := deploy.LaunchFlag(launch.Argv, flag); !ok || got != want {
		t.Fatalf("%s=%q, want %q (argv %v)", flag, got, want, launch.Argv)
	}
}

func onlyIluvatarSource(t *testing.T, spec *inferencecatalog.InferenceSpec, provider, repoID string) inferencecatalog.WeightSource {
	t.Helper()
	if len(spec.Weights.Sources) != 1 {
		t.Fatalf("profile %s sources = %+v, want exactly one", spec.Name, spec.Weights.Sources)
	}
	source := spec.Weights.Sources[0]
	if source.Provider != provider || source.RepoID != repoID {
		t.Fatalf("profile %s source = %+v, want %s/%s", spec.Name, source, provider, repoID)
	}
	return source
}

func iluvatarCatalogSnapshot(t *testing.T, st *store.Store) map[string]*store.InferenceModel {
	t.Helper()
	models, err := st.ListInferenceModels()
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]*store.InferenceModel, len(models))
	for index := range models {
		byID[models[index].ModelID] = &models[index]
	}
	return byID
}

// A package can extend official models. Only user profiles may be added
// or replaced. Compare the actual database projection, including weights,
// placement, estimates and documentation, ignoring reconciliation times.
func checkIluvatarImport(t *testing.T, before, after map[string]*store.InferenceModel, pkg inferencecatalog.Package) {
	t.Helper()
	for id, old := range before {
		current := after[id]
		if current == nil {
			t.Fatalf("lost model %s", id)
		}
		a, b := *old, *current
		a.Specs, b.Specs = nil, nil
		b.UpdatedAt = a.UpdatedAt
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("changed upstream metadata for %s", id)
		}
		for _, original := range old.Specs {
			found := slices.ContainsFunc(current.Specs, func(row store.InferenceSpecRow) bool {
				row.UpdatedAt = original.UpdatedAt
				return reflect.DeepEqual(row, original)
			})
			if !found {
				t.Fatalf("lost or changed original %s/%s", id, original.Name)
			}
		}
	}
	for _, model := range pkg.Catalog.Models {
		saved := after[model.ModelID]
		if saved == nil {
			t.Fatalf("missing model %s", model.ModelID)
		}
		for _, profile := range model.Specs {
			if !slices.ContainsFunc(saved.Specs, func(row store.InferenceSpecRow) bool {
				if row.Source != "user" || row.Name != profile.Name {
					return false
				}
				if want, ok := iluvatarRetrieval[model.ModelID]; ok {
					var contract inferenceapi.Contract
					if err := json.Unmarshal([]byte(row.APIContract), &contract); err != nil {
						t.Fatal(err)
					}
					if len(contract.Operations) != 1 || contract.Operations[0].Type != want.operation || contract.Operations[0].Endpoint != want.endpoint {
						t.Fatalf("wrong API after importing %s: %s", model.ModelID, row.APIContract)
					}
				}
				return row.Image == profile.Image && row.Args != "" && row.Env != "" &&
					row.WeightBytes == profile.WeightBytes && row.RuntimeWeightBytes == profile.RuntimeWeightBytes
			}) {
				t.Fatalf("missing imported profile %s/%s", model.ModelID, profile.Name)
			}
		}
	}
	checkIluvatarImportedCatalogFilters(t, after, pkg)
}

func TestIluvatarPackageExtendsTheOfficialCatalog(t *testing.T) {
	root, pkg := loadIluvatarPackage(t)
	var archive bytes.Buffer
	if err := inferencecatalog.PackPackage(&archive, os.DirFS(filepath.Join(root, "catalog"))); err != nil {
		t.Fatal(err)
	}
	run := newOfficialCatalogRun(t)
	if _, err := imagecatalog.SyncSeed(run.store.ImageCatalogRepo()); err != nil {
		t.Fatal(err)
	}
	var images []store.Image
	if err := run.store.DB().Where("source = ?", "official").Find(&images).Error; err != nil {
		t.Fatal(err)
	}
	if len(images) == 0 {
		t.Fatal("need the official image catalog")
	}
	before := iluvatarCatalogSnapshot(t, run.store)
	if q := before["qwen/qwen3-8b"]; q == nil || q.Source != "upstream" || len(q.Specs) == 0 {
		t.Fatal("need the upstream Qwen3-8B model and profiles")
	}
	const path = "/api/v1/inference-templates/import"
	for _, tc := range []struct {
		query  string
		status int
	}{
		{"", http.StatusOK}, {"", http.StatusConflict}, {"?overwrite=true", http.StatusOK},
	} {
		rec := run.do(http.MethodPost, path+tc.query, archive.Bytes())
		if rec.Code != tc.status {
			t.Fatalf("import%s: HTTP %d, want %d: %s", tc.query, rec.Code, tc.status, rec.Body.String())
		}
		checkIluvatarImport(t, before, iluvatarCatalogSnapshot(t, run.store), pkg)
	}
	for _, old := range images {
		current, err := run.store.ImageByRef(old.ImageRef)
		if err != nil || current == nil || current.ID != old.ID || current.Source != old.Source || current.Deprecated != old.Deprecated || current.Enabled != old.Enabled {
			t.Fatalf("template import changed upstream image %s", old.ImageRef)
		}
	}
}

func checkIluvatarRejectedPlacements(t *testing.T, resolver string, count int) {
	t.Helper()
	shapes := []placement.GPU{
		{Count: count, MinMemoryGiB: 31, NNodes: 1},
		{Count: count, MinMemoryGiB: 32, NNodes: 2},
	}
	for n := 1; n <= 4; n++ {
		if n != count {
			shapes = append(shapes, placement.GPU{Count: n, MinMemoryGiB: 32, NNodes: 1})
		}
	}
	for _, shape := range shapes {
		result, err := placement.Resolve(t.Context(), resolver, shape)
		if err != nil || result.Reason == "" {
			t.Fatalf("want a placement rejection for %+v, got %v, %v", shape, result, err)
		}
	}
}

// A placement resolver can accept a card count that the memory budget
// rules out. Exercise the real planner with the recorded card capacity,
// template GPU predicate and a full copy of the weights declared by each profile.
func iluvatarAdmission(t *testing.T, st *store.Store, node *store.Node, model inferencecatalog.InferenceModel, spec inferencecatalog.InferenceSpec) planning.Output {
	t.Helper()
	return iluvatarPlanningInput(t, node, model, spec).Evaluate(st)
}

func iluvatarPlanningInput(t *testing.T, node *store.Node, model inferencecatalog.InferenceModel, spec inferencecatalog.InferenceSpec) planning.Input {
	t.Helper()
	meta, err := json.Marshal(model.ModelConfig)
	if err != nil {
		t.Fatal(err)
	}
	config, err := deploy.Materialize(deploy.MaterializeInput{Engine: spec.Engine, TemplateArgs: spec.Args})
	if err != nil {
		t.Fatal(err)
	}
	rawGPUs, err := json.Marshal(spec.GPUs)
	if err != nil {
		t.Fatal(err)
	}
	validator, err := planning.TemplateGPUValidator(deploy.CatalogSelection{SpecName: spec.Name, GPUs: rawGPUs, Quantization: spec.Weights.Quantization})
	if err != nil {
		t.Fatal(err)
	}
	return planning.Input{
		Model: &store.Model{ID: 1, Name: model.ModelID, WeightBytes: spec.WeightBytes, Meta: string(meta)},
		Node:  node, Engine: spec.Engine, Quick: config.Quick,
		PlacementResolver: spec.Placement.Resolver,
		SpecWeightBytes:   spec.WeightBytes, RuntimeWeightBytes: spec.RuntimeWeightBytes,
		ValidateGPU: validator,
	}
}

func checkIluvatarAdmission(t *testing.T, st *store.Store, node *store.Node, model inferencecatalog.InferenceModel, spec inferencecatalog.InferenceSpec, want int, allowed bool) {
	t.Helper()
	result := iluvatarAdmission(t, st, node, model, spec).Result
	if !allowed {
		if result.OK {
			t.Fatalf("profile %s scheduled on %s, want refusal", spec.Name, node.GPUs[0].Name)
		}
		return
	}
	if !result.OK || result.Plan == nil {
		t.Fatalf("admission with %d free %s cards: %+v", len(node.GPUs), node.GPUs[0].Name, result.Message)
	}
	if got := len(result.Plan.GPUIndexes); got != want {
		t.Fatalf("planner assigned %d cards, want %d", got, want)
	}
}

func TestIluvatarPackageResolvesEveryProfileOnOneNode(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "iluvatar_admission"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("iluvatar-admission", store.HashToken("token"), "iluvatar-admission")
	if err != nil {
		t.Fatal(err)
	}
	node.GPUVendor, node.RuntimeDriver, node.OS, node.Arch = "iluvatar", "docker", "linux", "amd64"
	for i := 0; i < 4; i++ {
		node.GPUs = append(node.GPUs, store.GPU{Index: i, UUID: fmt.Sprintf("gpu-%d", i), Name: "MR-V100", ArchID: "MR-V100", MemoryTotal: 32 << 30, Vendor: node.GPUVendor})
	}
	_, pkg := loadIluvatarPackage(t)
	checkIluvatarPackageProfilesOnNodes(t, st, node, pkg)
}

// The pinned repositories carry both original/consolidated.00.pth and
// safetensors. Registration can report the full repository size. A new
// download needs space for both layouts even though vLLM loads just one.
func TestIluvatarLlamaStorageAndAdmission(t *testing.T) {
	_, pkg := loadIluvatarPackage(t)
	for _, tc := range []struct {
		id, spec                          string
		repository, safetensors, freeDisk int64
		tp                                int
	}{
		{"meta-llama/llama-3.1-8b-instruct", "bf16-vllm-iluvatar-mr-v100-tp1", 32132582323, 16060556376, 20 << 30, 1},
		{"meta-llama/llama-3.1-8b-instruct", "bf16-vllm-iluvatar-mr-v100-tp2", 32132582323, 16060556376, 20 << 30, 2},
		{"meta-llama/llama-3.2-3b-instruct", "bf16-vllm-iluvatar-mr-v100", 12862518047, 6425529048, 9 << 30, 1},
	} {
		t.Run(tc.id+"/"+tc.spec, func(t *testing.T) {
			model := iluvatarModel(t, pkg, tc.id)
			spec := iluvatarSpec(t, model, tc.spec)
			node := &store.Node{GPUVendor: "iluvatar", RuntimeDriver: "docker", OS: "linux", Arch: "amd64"}
			for i := 0; i < tc.tp; i++ {
				node.GPUs = append(node.GPUs, store.GPU{Index: i, Name: "MR-V100", ArchID: "MR-V100", Vendor: node.GPUVendor, MemoryTotal: 32 << 30})
			}
			input := iluvatarPlanningInput(t, node, *model, *spec)
			input.Model.WeightBytes = tc.repository
			got := input.Evaluate(nil)
			if !got.Result.OK || got.Result.Plan == nil || got.Result.Plan.TP != tc.tp || got.Breakdown.WeightBytes != tc.safetensors {
				t.Errorf("registered model: ok=%v reason=%s device weights=%d, want TP=%d with %d bytes", got.Result.OK, got.Result.Message.Code, got.Breakdown.WeightBytes, tc.tp, tc.safetensors)
			}
			usage, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: tc.freeDisk}})
			if err != nil {
				t.Fatal(err)
			}
			node.PathUsage = string(usage)
			input.Model.ID, input.Model.WeightBytes = 0, 0
			if fresh := input.Evaluate(nil).Result; fresh.OK || fresh.Message.Code != scheduler.ReasonInsufficientDisk {
				t.Errorf("fresh download: ok=%v reason=%s, want insufficient disk", fresh.OK, fresh.Message.Code)
			}
		})
	}
}

func TestIluvatarQwen3UsesPinnedWeightsAndEagerChat(t *testing.T) {
	_, pkg := loadIluvatarPackage(t)
	model := iluvatarModel(t, pkg, "qwen/qwen3-8b")
	single := iluvatarSpec(t, model, "bf16-vllm-iluvatar-mr-v100")
	tp2 := iluvatarSpec(t, model, "bf16-vllm-iluvatar-mr-v100-tp2")
	if model.ContextLength != 40960 || model.KVBytesPerToken["vllm"] != 147456 {
		t.Fatalf("qwen3-8b context/KV = %d/%d", model.ContextLength, model.KVBytesPerToken["vllm"])
	}
	if single.Image != iluvatarPrimaryImage || tp2.Image != iluvatarPrimaryImage || single.Weights.Quantization != "bf16" || tp2.Weights.Quantization != "bf16" {
		t.Fatalf("qwen3-8b profile identity changed: %+v %+v", single, tp2)
	}
	for _, spec := range []*inferencecatalog.InferenceSpec{single, tp2} {
		if len(spec.Weights.Sources) != 2 || spec.WeightBytes != 16397461896 || spec.GPUs.Vendor != "iluvatar" || spec.GPUs.Name != iluvatarRegularGPUName {
			t.Fatalf("qwen3-8b weights/hardware = %+v / %+v / %d", spec.Weights, spec.GPUs, spec.WeightBytes)
		}
		wantRevisions := map[string]string{
			"huggingface": "b968826d9c46dd6066d109eabc6255188de91218",
			"modelscope":  "26028140be3ee69b82b1d1450179ab71bb1121b9",
		}
		for _, source := range spec.Weights.Sources {
			if source.RepoID != "Qwen/Qwen3-8B" || source.Revision != wantRevisions[source.Provider] {
				t.Fatalf("qwen3-8b source = %+v", source)
			}
		}
	}
	launch := resolveIluvatarLaunch(t, single, 1)
	if got := strings.Join(launch.Entrypoint, " "); got != "/usr/local/bin/vllm serve" {
		t.Fatalf("entrypoint = %q", got)
	}
	for flag, want := range map[string]string{
		"--dtype":                  "bfloat16",
		"--max-model-len":          "2048",
		"--max-num-seqs":           "1",
		"--max-num-batched-tokens": "256",
		"--gpu-memory-utilization": "0.7",
		"--tensor-parallel-size":   "1",
	} {
		requireIluvatarFlag(t, launch, flag, want)
	}
	if !slices.Contains(launch.Argv, "--enforce-eager") {
		t.Fatalf("eager execution missing from argv %v", launch.Argv)
	}
	if single.API == nil || single.API.HealthEndpoint != "/health" || len(single.API.Operations) != 1 || single.API.Operations[0].Type != "openai.chat" {
		t.Fatalf("qwen3-8b API contract = %+v", single.API)
	}

}

// Public sources may reuse a registered local mirror. A local quantization
// therefore needs its own repository ID even with a different provider.
func TestIluvatarQwen4CannotSubstituteLocalQuantizedWeightsForBF16(t *testing.T) {
	_, pkg := loadIluvatarPackage(t)
	model := iluvatarModel(t, pkg, "qwen/qwen4-35b-a3b")
	bf16 := iluvatarSpec(t, model, "bf16-vllm-iluvatar-mr-v100-tp4")
	source := onlyIluvatarSource(t, bf16, "huggingface", "Qwen/Qwen4-35B-A3B")
	full := &store.Model{Source: source.Provider, SourceID: source.RepoID, Revision: source.Revision}
	if !deployment.TemplateWeightMatchesModel(source, full) {
		t.Fatal("BF16 cannot find its published checkpoint")
	}
	for _, name := range []string{"w4a8-vllm-iluvatar-mr-v100-tp2", "w4a8-vllm-iluvatar-mr-v100-tp4", iluvatarCompatProfile} {
		spec := iluvatarSpec(t, model, name)
		if len(spec.Weights.Sources) != 1 {
			t.Fatalf("%s needs one local source", name)
		}
		local := spec.Weights.Sources[0]
		quantized := &store.Model{Source: "local", SourceID: local.RepoID}
		if deployment.TemplateWeightMatchesModel(source, quantized) || deployment.TemplateWeightMatchesModel(local, full) {
			t.Errorf("%s and BF16 can select each other's checkpoint", name)
		}
		if !deployment.TemplateWeightMatchesModel(local, quantized) {
			t.Errorf("%s cannot find its local checkpoint", name)
		}
	}
}

func TestIluvatarQwen4DistinguishesLocalQuantizedWeights(t *testing.T) {
	_, pkg := loadIluvatarPackage(t)
	qwen4 := iluvatarModel(t, pkg, "qwen/qwen4-35b-a3b")
	if qwen4.ContextLength != 1048576 || len(qwen4.Specs) != 5 {
		t.Fatalf("qwen4 model = %+v", qwen4)
	}
	localTP2 := iluvatarSpec(t, qwen4, "w4a8-vllm-iluvatar-mr-v100-tp2")
	localTP4 := iluvatarSpec(t, qwen4, "w4a8-vllm-iluvatar-mr-v100-tp4")
	compat := iluvatarSpec(t, qwen4, iluvatarCompatProfile)
	officialBF16 := iluvatarSpec(t, qwen4, "bf16-vllm-iluvatar-mr-v100-tp4")
	onlyIluvatarSource(t, localTP2, "local", "Qwen/Qwen4-35B-A3B-W4A8")
	onlyIluvatarSource(t, localTP4, "local", "Qwen/Qwen4-35B-A3B-W4A8")
	onlyIluvatarSource(t, compat, "local", "Qwen/Qwen4-35B-A3B-W4A8")
	officialSource := onlyIluvatarSource(t, officialBF16, "huggingface", "Qwen/Qwen4-35B-A3B")
	if officialSource.Revision != "c06f0c19d9411aba77f8d5948f69ae825c7161cb" {
		t.Fatalf("qwen4 official revision = %q", officialSource.Revision)
	}
	if localTP2.WeightBytes != 44025200025 || localTP4.WeightBytes != 44025200025 || officialBF16.WeightBytes != 113646722552 {
		t.Fatalf("qwen4 weight bytes = %d/%d/%d", localTP2.WeightBytes, localTP4.WeightBytes, officialBF16.WeightBytes)
	}
	if localTP2.Image != iluvatarQwen4Image || localTP4.Image != iluvatarQwen4Image || officialBF16.Image != iluvatarQwen4Image {
		t.Fatalf("qwen4 image family changed")
	}

	localLaunch := resolveIluvatarLaunch(t, localTP2, 2)
	requireIluvatarFlag(t, localLaunch, "--dtype", "auto")
	requireIluvatarFlag(t, localLaunch, "--gpu-memory-utilization", "0.9")
	requireIluvatarFlag(t, localLaunch, "--tensor-parallel-size", "2")
	if !slices.Contains(localLaunch.Argv, "--default-chat-template-kwargs.enable_thinking=false") {
		t.Fatalf("qwen4 local profile lost thinking-off arg: %v", localLaunch.Argv)
	}
	localTP4Launch := resolveIluvatarLaunch(t, localTP4, 4)
	requireIluvatarFlag(t, localTP4Launch, "--gpu-memory-utilization", "0.7")
	requireIluvatarFlag(t, localTP4Launch, "--tensor-parallel-size", "4")
	officialLaunch := resolveIluvatarLaunch(t, officialBF16, 4)
	requireIluvatarFlag(t, officialLaunch, "--dtype", "bfloat16")
	requireIluvatarFlag(t, officialLaunch, "--gpu-memory-utilization", "0.95")
	requireIluvatarFlag(t, officialLaunch, "--tensor-parallel-size", "4")
	if slices.Contains(officialLaunch.Argv, "--default-chat-template-kwargs.enable_thinking=false") {
		t.Fatalf("official qwen4 profile inherited the local thinking override: %v", officialLaunch.Argv)
	}
	checkIluvatarDuoCompatProfile(t, localTP2, compat)

	fp8Spec := iluvatarSpec(t, qwen4, "fp8-vllm-iluvatar-mr-v100-tp4")
	if fp8Spec.Weights.Quantization != "fp8" || len(fp8Spec.Weights.Sources) != 2 || fp8Spec.WeightBytes != 60165780266 {
		t.Fatalf("qwen4 fp8 profile = %+v", fp8Spec)
	}
	for _, source := range fp8Spec.Weights.Sources {
		if source.Provider == "local" || source.RepoID != "Qwen/Qwen4-35B-A3B-FP8" {
			t.Fatalf("qwen4 fp8 source = %+v", source)
		}
	}

}

func TestIluvatarGLMUsesTextCompletions(t *testing.T) {
	_, pkg := loadIluvatarPackage(t)
	glm := iluvatarModel(t, pkg, "zai-org/glm-4-9b-hf")
	if glm.ContextLength != 8192 || glm.KVBytesPerToken["vllm"] != 40960 || len(glm.Specs) != 1 {
		t.Fatalf("glm-4-9b model = %+v", glm)
	}
	glmUpstream := iluvatarSpec(t, glm, "bf16-vllm-iluvatar-mr-v100")
	if len(glmUpstream.Weights.Sources) != 2 {
		t.Fatalf("glm-4-9b sources: %+v", glmUpstream.Weights.Sources)
	}
	spec := glmUpstream
	if spec.API == nil || spec.API.HealthEndpoint != "/health" || len(spec.API.Operations) != 1 {
		t.Fatalf("glm-4-9b API = %+v", spec.API)
	}
	operation := spec.API.Operations[0]
	if operation.Type != "openai.completions" || operation.Endpoint != "/v1/completions" || operation.RequestEncoding != "json" || operation.Mode != "stream" {
		t.Fatalf("glm-4-9b completion operation = %+v", operation)
	}
	upstreamLaunch := resolveIluvatarLaunch(t, glmUpstream, 1)
	requireIluvatarFlag(t, upstreamLaunch, "--dtype", "bfloat16")
	requireIluvatarFlag(t, upstreamLaunch, "--gpu-memory-utilization", "0.7")
	if !slices.Contains(upstreamLaunch.Argv, "--trust-remote-code") {
		t.Fatalf("glm-4-9b upstream profile lost trust-remote-code: %v", upstreamLaunch.Argv)
	}
}

var iluvatarRetrieval = map[string]struct {
	repo, operation, endpoint string
	inputs                    []string
}{
	"baai/bge-m3":             {"BAAI/bge-m3", "openai.embeddings", "/v1/embeddings", []string{"input"}},
	"baai/bge-reranker-v2-m3": {"BAAI/bge-reranker-v2-m3", "openai.rerank", "/v1/rerank", []string{"query", "documents"}},
}

// A pooling service can be healthy while the example still sends a chat
// request. Exercise the same request builder as the template detail page.
func TestIluvatarRetrievalProfilesServeTheirDeclaredInputs(t *testing.T) {
	_, pkg := loadIluvatarPackage(t)
	for id, want := range iluvatarRetrieval {
		t.Run(id, func(t *testing.T) {
			model := iluvatarModel(t, pkg, id)
			spec := iluvatarSpec(t, model, "bf16-vllm-iluvatar-mr-v100")
			if spec.API == nil || len(spec.API.Operations) != 1 {
				t.Fatal("expected a single retrieval operation")
			}
			op := spec.API.Operations[0]
			if op.Type != want.operation || op.Mode != "sync" || op.RequestEncoding != "json" {
				t.Fatalf("unexpected operation: %+v", op)
			}
			example, err := inferenceapi.BuildExample(op, want.repo)
			if err != nil {
				t.Fatal(err)
			}
			var body map[string]any
			if err := json.Unmarshal(example.Request.Body, &body); err != nil {
				t.Fatal(err)
			}
			if example.Request.Endpoint != want.endpoint || body["model"] != want.repo || body["messages"] != nil {
				t.Fatalf("unexpected retrieval request: %+v", example.Request)
			}
			for _, input := range want.inputs {
				if body[input] == nil {
					t.Fatalf("example omits %s", input)
				}
			}
			sources := map[string]string{}
			for _, src := range spec.Weights.Sources {
				if src.RepoID != want.repo {
					t.Fatalf("wrong weights: %s", src.RepoID)
				}
				sources[src.Provider] = src.Revision
			}
			if len(sources["huggingface"]) != 40 || len(sources["modelscope"]) != 40 {
				t.Fatal("both providers need a pinned revision")
			}
			launch := resolveIluvatarLaunch(t, spec, 1)
			requireIluvatarFlag(t, launch, "--runner", "pooling")
			requireIluvatarFlag(t, launch, "--dtype", "bfloat16")
			if slices.Contains(launch.Argv, "--task") || slices.Contains(launch.Argv, "--trust-remote-code") {
				t.Fatalf("unexpected legacy task or remote code in %v", launch.Argv)
			}
		})
	}
}
