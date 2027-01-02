package seed

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// These optional profiles run one GB10 per node. The engine consumes the
// node count and rank directly, including the three-way native shard layout.
func TestImportableDGXSpark1214(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "build", "inference-templates", "deepseek-v41-1214-dgx", "dgx-spark.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := inferencecatalog.ParseYAML(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Models) != 1 || cat.Models[0].Source != "user" || cat.Models[0].ModelID != "deepseek-ai/deepseek-v4.1-flash-1214" {
		t.Fatal("expected one user catalog for DeepSeek-V4.1-Flash-1214")
	}
	if err := inferencecatalog.ValidateWrittenDockerArgs(cat); err != nil {
		t.Fatal(err)
	}
	model := cat.Models[0]
	original, pico := catalogSpec(t, model.ModelID, "fp8-pico-nvidia-gb10-tp4")
	cfg, canonical := model.ModelConfig, original.ModelConfig
	if !slices.Equal(model.InputModalities, []string{"text"}) || cfg == nil || cfg.HasMultimodalTower() {
		t.Error("standalone text profiles must not reserve a multimodal encoder")
	}
	if cfg == nil || canonical == nil || cfg.NumAttentionHeads != canonical.NumAttentionHeads ||
		cfg.HiddenSize != canonical.HiddenSize || cfg.NumHiddenLayers != canonical.NumHiddenLayers {
		t.Error("text dimensions must match the upstream checkpoint")
	}
	st := importDGX1214(t, cat, original)
	// Protect the declared admission thresholds and units. See the package
	// README for the limits of the hardware observations behind these tests.
	profiles := map[string]struct {
		engine        string
		nodes, tp, pp int
		subfolder     string
		memoryMiB     int64
	}{
		"exl3-hyperflare-gb10-x1-yaoning": {"hyperflare", 1, 1, 1, "", 108 << 10},
		// The generic scheduler requires TP to divide 64 attention heads.
		// TP1 x PP3 allocates the three ranks without requesting generic TP3.
		"fp4-spark-engine-gb10-tp3-yaoning": {"spark-engine", 3, 1, 3, "", 103 << 10},
		"fp8-sparking-gb10-tp4-yaoning":     {"sparking", 4, 4, 1, "rank${GPUWORKS_NODE_RANK}", 95 << 10},
	}
	if len(model.Specs) != len(profiles) {
		t.Fatal("unexpected DGX profile count")
	}
	for _, s := range model.Specs {
		t.Run(s.Name, func(t *testing.T) {
			want, ok := profiles[s.Name]
			if !ok || s.Engine != "callable" || s.Placement == nil {
				t.Fatal("unexpected callable profile")
			}
			if want.subfolder != "" && (s.API == nil || pico.API == nil || s.API.TokenizerRef == "" || s.API.TokenizerRef != pico.API.TokenizerRef) {
				t.Error("rank-scoped Pico weights need the same pinned benchmark tokenizer as Pico TP4")
			}
			if !strings.Contains(s.Image, "/dgx-1214-"+want.engine+"@sha256:") || !slices.Equal(s.Entrypoint, []string{"/usr/bin/python3", "-u", "/opt/yaoning/serve.py", want.engine}) {
				t.Fatal("image and launcher must identify the same engine")
			}
			if len(s.Dirs) != 1 || s.Dirs[0].MountPath != "/state" || !slices.Contains(s.Args, "/state") {
				t.Fatal("missing deployment storage")
			}
			if want.nodes == 1 && s.Dirs[0].LimitBytes < 487<<30 {
				t.Error("insufficient scratch space for the initial EXL3 export")
			}
			if len(s.Weights.Sources) == 0 {
				t.Fatal("missing weights")
			}
			for _, src := range s.Weights.Sources {
				if src.Subfolder != want.subfolder || len(src.Revision) != 40 {
					t.Errorf("unexpected weight source %s at %q", src.RepoID, src.Subfolder)
				}
			}
			if want.nodes == 1 {
				if s.MultiNode != nil {
					t.Fatal("unexpected multi-node layout")
				}
			} else if layout := s.MultiNode.Effective(); layout == nil || layout.Nodes != want.nodes || layout.TP != want.tp || layout.PP != want.pp || layout.Replicas != 1 {
				t.Fatalf("incorrect layout %+v", layout)
			}
			if !containsPair(s.Args, "--nodes", "${GPUWORKS_NNODES}") || !containsPair(s.Args, "--rank", "${GPUWORKS_NODE_RANK}") {
				t.Error("the launcher must use the assigned node count and rank")
			}
			for _, c := range []struct {
				cards, nodes int
				accept       bool
			}{{1, want.nodes, true}, {2, want.nodes, false}, {1, want.nodes + 1, false}} {
				res, err := placement.Resolve(context.Background(), s.Placement.Resolver, placement.GPU{Count: c.cards, NNodes: c.nodes, Vendor: "nvidia", MinMemoryGiB: 119})
				if err != nil {
					t.Fatal(err)
				}
				if (res.Reason == "") != c.accept {
					t.Errorf("cards=%d nodes=%d reason=%q", c.cards, c.nodes, res.Reason)
				}
				if c.accept && res.GPUMemoryMiBPerDevice != want.memoryMiB {
					t.Errorf("per-device requirement = %d MiB, want %d", res.GPUMemoryMiBPerDevice, want.memoryMiB)
				}
			}
			shape := parallelism.Spec{TP: want.tp, PP: want.pp, NNodes: want.nodes, DP: 1}
			checkDGX1214Admission(t, st, model, s, shape, want.memoryMiB)
		})
	}
}

func importDGX1214(t *testing.T, cat inferencecatalog.FlatCatalog, original inferencecatalog.InferenceModel) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "catalog.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// Only the matching upstream model participates in this merge.
	upstream := inferencecatalog.FlatCatalog{Models: []inferencecatalog.InferenceModel{original}}
	if err := inferencecatalog.ReconcileUpstreamCatalog(st, upstream, ""); err != nil {
		t.Fatal(err)
	}
	id := cat.Models[0].ModelID
	before, err := st.InferenceModelByModelID(id)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := inferencecatalog.ToFlatStoreModels(cat)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Concat(before.Specs, rows[0].Specs)
	if err := st.ImportUserInferenceCatalog(rows, false); err != nil {
		t.Fatal(err)
	}
	after, err := st.InferenceModelByModelID(id)
	if err != nil {
		t.Fatal(err)
	}
	if after.Source != "upstream" || after.ModelConfig != before.ModelConfig || after.InputModalities != before.InputModalities {
		t.Fatal("user profiles replaced upstream model metadata")
	}
	if len(after.Specs) != len(want) {
		t.Fatal("unexpected number of profiles after import")
	}
	for _, spec := range want {
		if !slices.ContainsFunc(after.Specs, func(got store.InferenceSpecRow) bool {
			return got.Name == spec.Name && got.Source == spec.Source && got.Image == spec.Image
		}) {
			t.Errorf("missing %s profile %s after import", spec.Source, spec.Name)
		}
	}
	return st
}

func checkDGX1214Admission(t *testing.T, st *store.Store, model inferencecatalog.InferenceModel, spec inferencecatalog.InferenceSpec, shape parallelism.Spec, needMiB int64) {
	t.Helper()
	predicate := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, Name: spec.GPUs.Name, CC: spec.GPUs.CC}
	for name, want := range map[string]bool{"GB10": true, "NVIDIA GB10": true, "GB100": false, "B200": false} {
		gpu := chipmatch.ReportedGPU(name, "nvidia", "sm_121", "12.1")
		if chipmatch.Evaluate(gpu, predicate).Matched != want {
			t.Errorf("unexpected GPU match for %s", name)
		}
	}
	meta, err := json.Marshal(model.ModelConfig)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 2 << 40}})
	if err != nil {
		t.Fatal(err)
	}
	launch, err := deploy.Materialize(deploy.MaterializeInput{Engine: spec.Engine, TemplateArgs: spec.Args})
	if err != nil {
		t.Fatal(err)
	}
	node := &store.Node{UUID: "gb10", GPUVendor: "nvidia", PathUsage: string(paths), GPUs: []store.GPU{{
		Name: "NVIDIA GB10", Vendor: "nvidia", ArchID: "sm_121", ComputeCapability: "12.1",
	}}}
	in := planning.Input{
		Model: &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
		Node:  node, Engine: spec.Engine, Quick: launch.Quick, Parallel: shape,
		RuntimeWeightBytes: spec.RuntimeWeightBytes, PlacementResolver: spec.Placement.Resolver,
	}
	if spec.Weights.Sources[0].Subfolder != "" {
		in.WeightRanks = shape.NNodes
	}
	// Smallest GB10 reported in the December 2026 runs, rounded down to MiB.
	// The other two capacities are synthetic admission boundaries.
	const gb10MiB = 122542
	for _, tc := range []struct {
		mib  int64
		fits bool
	}{{gb10MiB, true}, {needMiB, true}, {needMiB - 1, false}} {
		mib := tc.mib
		node.GPUs[0].MemoryTotal = mib << 20
		out := in.Evaluate(st)
		if out.PlacementError != nil {
			t.Fatal(out.PlacementError)
		}
		if !tc.fits {
			if out.Result.OK || out.Result.Message.Code != scheduler.ReasonNoFit {
				t.Fatalf("expected no_fit for %d MiB, got %+v", mib, out.Result)
			}
			continue
		}
		if !out.Result.OK || out.Result.Plan == nil || out.Result.Plan.PerGPUBytes != needMiB<<20 || out.Breakdown.CapacityBytes != mib<<20 {
			t.Fatalf("unexpected whole-card plan for %d MiB: %+v", mib, out.Result)
		}
		if mib == gb10MiB {
			checkDGX1214Ranks(t, spec, shape, launch, out.Placement)
		}
	}
}

func checkDGX1214Ranks(t *testing.T, spec inferencecatalog.InferenceSpec, shape parallelism.Spec, launch deploy.Materialized, result placement.Result) {
	t.Helper()
	engine, err := deploy.SelectEngine(spec.Engine)
	if err != nil {
		t.Fatal(err)
	}
	for rank := range shape.NNodes {
		params := deploy.Params{
			ModelPath: "/model", ServedName: "dgx-chat", APIPort: 30000, AssignedGPUs: 1,
			TensorParallel: shape.TP, PipelineParallel: shape.PP, NNodes: shape.NNodes, NodeRank: rank,
			Headless: rank > 0, Quick: launch.Quick, TemplateArgs: launch.TemplateResidual, TemplateEnv: spec.Env,
		}
		if params.Headless {
			params.APIPort = 0
		}
		cmd, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
			Engine: engine, Image: spec.Image, Entrypoint: spec.Entrypoint, Params: params,
			PlacementVariables: result.Variables, APIContract: spec.API, TemplateDockerArgs: spec.DockerArgs,
			TemplateMemlockUnlimited: spec.MemlockUnlimited, TemplateShmBytes: spec.ShmBytes,
		})
		if err != nil {
			t.Fatalf("rank %d: %v", rank, err)
		}
		if cmd.ShmBytes != engine.Profile().ShmBytes || !containsPair(cmd.DockerArgs, "--ulimit", "memlock=-1:-1") ||
			!containsPair(cmd.DockerArgs, "--security-opt", "seccomp=unconfined") {
			t.Errorf("rank %d container settings: shm=%d args=%v", rank, cmd.ShmBytes, cmd.DockerArgs)
		}
		if !slices.Equal(cmd.Entrypoint, spec.Entrypoint) || !containsPair(cmd.Argv, "--nodes", strconv.Itoa(shape.NNodes)) ||
			!containsPair(cmd.Argv, "--rank", strconv.Itoa(rank)) || !containsPair(cmd.Argv, "--weights", "/model") ||
			!containsPair(cmd.Argv, "--served-name", params.ServedName) || !containsPair(cmd.Argv, "--port", strconv.Itoa(params.APIPort)) {
			t.Errorf("rank %d command: %v %v", rank, cmd.Entrypoint, cmd.Argv)
		}
		if (shape.NNodes > 1 && !containsPair(cmd.Argv, "--peers", proto.PeersFileMountPath)) ||
			(shape.NNodes == 1 && slices.Contains(cmd.Argv, "--peers")) {
			t.Errorf("rank %d peers argument: %v", rank, cmd.Argv)
		}
	}
}
