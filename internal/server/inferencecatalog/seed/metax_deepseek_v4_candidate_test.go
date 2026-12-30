package seed

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestMetaXN260DeepSeekV4CandidateTemplate(t *testing.T) {
	yamlPath := filepath.Join("..", "..", "..", "..", "build", "inference-templates", "metax-n260-deepseek-v4", "deepseek-v4-flash.yaml")
	raw, err := os.ReadFile(yamlPath)
	if err != nil {
		t.Fatalf("read candidate template: %v", err)
	}
	parsed, err := inferencecatalog.ParseYAML(raw)
	if err != nil {
		t.Fatalf("ParseYAML(%s): %v", yamlPath, err)
	}
	if len(parsed.Models) != 2 {
		t.Fatalf("got %d models, want 2", len(parsed.Models))
	}
	if warnings := inferencecatalog.CatalogWarnings(parsed); len(warnings) != 0 {
		t.Fatalf("unexpected catalog warnings: %+v", warnings)
	}

	cat, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	builtinByID := make(map[string]inferencecatalog.InferenceModel, len(cat.Models))
	for _, m := range cat.Models {
		builtinByID[m.ModelID] = m
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "metax_dsv4.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 4 << 40}})
	if err != nil {
		t.Fatal(err)
	}

	wantModels := map[string]struct {
		repoID string
		memMiB int64
	}{
		"deepseek-ai/deepseek-v4-flash":      {repoID: "metax-tech/DeepSeek-V4-Flash-FlexSMQ-AWQ-W8A8", memMiB: 40000},
		"deepseek-ai/deepseek-v4-flash-0731": {repoID: "metax-tech/DeepSeek-V4-Flash-0731-W8A8", memMiB: 41000},
	}

	// Verify user import merges into seeded built-in models without replacing upstream specs or metadata.
	upstreamSeed := make([]inferencecatalog.InferenceModel, 0, len(wantModels))
	for modelID := range wantModels {
		base, ok := builtinByID[modelID]
		if !ok {
			t.Fatalf("built-in catalog missing model %q", modelID)
		}
		upstreamSeed = append(upstreamSeed, base)
	}
	upstreamRows, err := inferencecatalog.ToFlatStoreModels(inferencecatalog.FlatCatalog{Models: upstreamSeed})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReconcileInferenceCatalog(upstreamRows); err != nil {
		t.Fatal(err)
	}
	userRows, err := inferencecatalog.ToFlatStoreModels(parsed)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ImportUserInferenceCatalog(userRows, false); err != nil {
		t.Fatalf("ImportUserInferenceCatalog: %v", err)
	}
	for modelID := range wantModels {
		gotModel, err := st.InferenceModelByModelID(modelID)
		if err != nil {
			t.Fatalf("InferenceModelByModelID(%q): %v", modelID, err)
		}
		var sawUpstream, sawUser bool
		for _, s := range gotModel.Specs {
			if s.Source == "upstream" {
				sawUpstream = true
			}
			if s.Name == "w8a8-vllm-metax-n260-tp8" && s.Source == "user" {
				sawUser = true
			}
		}
		if !sawUpstream || !sawUser {
			t.Fatalf("%s: expected both upstream and imported user specs, got %d specs (upstream=%v user=%v)", modelID, len(gotModel.Specs), sawUpstream, sawUser)
		}
	}

	eng, err := deploy.SelectEngine(deploy.EngineVLLM)
	if err != nil {
		t.Fatal(err)
	}

	for _, imported := range parsed.Models {
		want, ok := wantModels[imported.ModelID]
		if !ok {
			t.Fatalf("unexpected model_id %q", imported.ModelID)
		}
		base, ok := builtinByID[imported.ModelID]
		if !ok {
			t.Fatalf("built-in catalog missing model %q", imported.ModelID)
		}
		if len(imported.Specs) != 1 {
			t.Fatalf("%s: got %d specs, want 1", imported.ModelID, len(imported.Specs))
		}
		spec := imported.Specs[0]

		t.Run(imported.ModelID, func(t *testing.T) {
			if spec.Name != "w8a8-vllm-metax-n260-tp8" {
				t.Errorf("spec name = %q, want w8a8-vllm-metax-n260-tp8", spec.Name)
			}
			if spec.Engine != "vllm" {
				t.Errorf("engine = %q, want vllm", spec.Engine)
			}
			if !strings.HasSuffix(spec.Image, ":maca3.9.0-vllm0.32.0-r1") {
				t.Errorf("image = %q, want maca3.9.0-vllm0.32.0-r1", spec.Image)
			}
			if len(spec.ImageSources) == 0 {
				t.Errorf("uncatalogued runner image %s must declare public image_sources", spec.Image)
			}
			for _, src := range spec.ImageSources {
				if !strings.HasPrefix(src, "swr.") && !strings.HasPrefix(src, "docker.io/") && !strings.HasPrefix(src, "quay.io/") {
					t.Errorf("image_sources entry %q must use a public registry", src)
				}
			}
			if !slices.Equal(spec.Entrypoint, []string{"/opt/conda/bin/vllm", "serve"}) {
				t.Errorf("entrypoint = %v, want [/opt/conda/bin/vllm serve]", spec.Entrypoint)
			}
			if len(spec.Weights.Sources) != 1 || spec.Weights.Sources[0].Provider != "modelscope" || spec.Weights.Sources[0].RepoID != want.repoID {
				t.Errorf("weights sources = %+v, want ModelScope %s", spec.Weights.Sources, want.repoID)
			}
			for _, forbidden := range []string{"MACA_VISIBLE_DEVICES", "CUDA_VISIBLE_DEVICES"} {
				if _, exists := spec.Env[forbidden]; exists {
					t.Errorf("spec env must not set %s", forbidden)
				}
			}
			if got := spec.Env["VLLM_ENGINE_READY_TIMEOUT_S"]; got != "1800" {
				t.Errorf("spec env VLLM_ENGINE_READY_TIMEOUT_S = %q, want 1800", got)
			}
			for _, pair := range [][2]string{
				{"--tensor-parallel-size", "8"},
				{"--max-model-len", "131072"},
				{"--gpu-memory-utilization", "0.9"},
				{"--max-num-batched-tokens", "16384"},
				{"--max-num-seqs", "16"},
				{"--block-size", "256"},
				{"--tokenizer-mode", "deepseek_v4"},
				{"--tool-call-parser", "deepseek_v4"},
				{"--reasoning-parser", "deepseek_v4"},
			} {
				if !containsArgumentPair(spec.Args, pair[0], pair[1]) {
					t.Errorf("args missing %s %s: %v", pair[0], pair[1], spec.Args)
				}
			}

			// Verify GPU name predicate matches reported & branded N260 names and rejects others.
			pred := chipmatch.Predicate{
				Vendor: spec.GPUs.Vendor,
				CC:     spec.GPUs.CC,
				Name:   spec.GPUs.Name,
				ArchID: spec.GPUs.ArchID,
			}
			for _, tc := range []struct {
				vendor string
				card   string
				match  bool
			}{
				{accelerator.VendorMetaX, "MXN260", true},
				{accelerator.VendorMetaX, "MetaX N260", true},
				{accelerator.VendorMetaX, "N260", true},
				{accelerator.VendorMetaX, "MetaX MXN260", true},
				{accelerator.VendorMetaX, "MXC550", false},
				{accelerator.VendorNVIDIA, "N260", false},
			} {
				gpu := chipmatch.ReportedGPU(accelerator.NormalizeGPUName(tc.card), tc.vendor, "", "")
				if got := chipmatch.Evaluate(gpu, pred).Matched; got != tc.match {
					t.Errorf("chipmatch(%s, %s) = %v, want %v", tc.vendor, tc.card, got, tc.match)
				}
			}

			// Verify Starlark placement resolver on 8x 64 GiB N260 and rejections.
			names8 := make([]string, 8)
			mems8 := make([]float64, 8)
			for i := range 8 {
				names8[i], mems8[i] = "MXN260", 64
			}
			okRes, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
				Count:        8,
				NNodes:       1,
				Vendor:       accelerator.VendorMetaX,
				Names:        names8,
				MemoriesGiB:  mems8,
				MinMemoryGiB: 64,
			})
			if err != nil || okRes.Reason != "" {
				t.Fatalf("resolve(8x64GiB) = %+v, err=%v", okRes, err)
			}
			if okRes.GPUMemoryMiBPerDevice != want.memMiB {
				t.Errorf("gpu_memory_mib_per_device = %d, want %d", okRes.GPUMemoryMiBPerDevice, want.memMiB)
			}
			for _, bad := range []struct {
				count, nnodes int
				memGiB        float64
			}{
				{count: 2, nnodes: 1, memGiB: 64},
				{count: 4, nnodes: 1, memGiB: 64},
				{count: 8, nnodes: 2, memGiB: 64},
				{count: 8, nnodes: 1, memGiB: 48},
			} {
				names := make([]string, bad.count)
				mems := make([]float64, bad.count)
				for i := range names {
					names[i], mems[i] = "MXN260", bad.memGiB
				}
				r, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
					Count:        bad.count,
					NNodes:       bad.nnodes,
					Vendor:       accelerator.VendorMetaX,
					Names:        names,
					MemoriesGiB:  mems,
					MinMemoryGiB: bad.memGiB,
				})
				if err != nil {
					t.Fatalf("resolve(%+v) error: %v", bad, err)
				}
				if r.Reason == "" {
					t.Errorf("resolve(%+v) unexpectedly accepted", bad)
				}
			}

			meta, err := json.Marshal(base.ModelConfig)
			if err != nil {
				t.Fatal(err)
			}

			// Full deploy.Materialize + planning.Input.Evaluate against an 8x 64 GiB MXN260 node.
			for _, tc := range []struct {
				name   string
				count  int
				manual []int
				memGiB int64
				fits   bool
			}{
				{name: "auto_8x64GiB_N260", count: 8, memGiB: 64, fits: true},
				{name: "manual_8x64GiB_N260", count: 8, manual: []int{0, 1, 2, 3, 4, 5, 6, 7}, memGiB: 64, fits: true},
				{name: "2x64GiB_N260_rejected", count: 2, memGiB: 64, fits: false},
				{name: "8x48GiB_N260_rejected", count: 8, memGiB: 48, fits: false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					gpus := make([]store.GPU, tc.count)
					cards := make([]deploy.CardFacts, tc.count)
					for i := range tc.count {
						gpus[i] = store.GPU{
							Index:       i,
							Name:        "MXN260",
							Vendor:      accelerator.VendorMetaX,
							ArchID:      "MXN260",
							MemoryTotal: tc.memGiB << 30,
						}
						cards[i] = deploy.CardFacts{Name: gpus[i].Name, MemoryTotalBytes: gpus[i].MemoryTotal}
					}
					node := &store.Node{
						UUID:          "metax-n260-8card-node",
						OS:            "linux",
						Arch:          "amd64",
						RuntimeDriver: accelerator.RuntimeDocker,
						GPUVendor:     accelerator.VendorMetaX,
						GPUs:          gpus,
						PathUsage:     string(paths),
					}
					materialized, err := deploy.Materialize(deploy.MaterializeInput{
						Engine:       spec.Engine,
						TemplateArgs: spec.Args,
						Cards:        cards,
					})
					if err != nil {
						t.Fatal(err)
					}
					out := (planning.Input{
						Model:              &store.Model{Name: base.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
						Node:               node,
						Engine:             spec.Engine,
						Quick:              materialized.Quick,
						GPUIndexes:         tc.manual,
						RuntimeWeightBytes: spec.RuntimeWeightBytes,
						KVBytesPerToken:    base.KVBytesPerToken[spec.Engine],
						PlacementResolver:  spec.Placement.Resolver,
					}).Evaluate(st)
					if out.Result.OK != tc.fits || out.PlacementError != nil {
						t.Fatalf("admitted=%v, want %v; result=%+v; placement_err=%v", out.Result.OK, tc.fits, out.Result, out.PlacementError)
					}
					if tc.fits {
						if out.Result.Plan == nil || out.Result.Plan.TP != 8 || len(out.Result.Plan.GPUIndexes) != 8 {
							t.Fatalf("unexpected plan: %+v", out.Result.Plan)
						}
						if !out.Breakdown.Fits {
							t.Fatalf("breakdown.Fits = false: %+v", out.Breakdown)
						}
						if out.Breakdown.EstimatedKVTokens < 131072 {
							t.Fatalf("EstimatedKVTokens = %d, want >= 131072 (breakdown=%+v)", out.Breakdown.EstimatedKVTokens, out.Breakdown)
						}
						for _, w := range out.Warnings {
							if w.Code == messages.WarningPlanningKVBelowContext {
								t.Fatalf("unexpected KV-below-context warning: %+v", w)
							}
						}
						if tc.name == "auto_8x64GiB_N260" {
							launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
								Engine:                   eng,
								Image:                    spec.Image,
								Entrypoint:               spec.Entrypoint,
								APIContract:              spec.API,
								TemplateShmBytes:         spec.ShmBytes,
								TemplateMemlockUnlimited: spec.MemlockUnlimited,
								DefaultStartTimeoutSec:   1800,
								Params: deploy.Params{
									Vendor:         accelerator.VendorMetaX,
									RuntimeDriver:  accelerator.RuntimeDocker,
									ModelPath:      "/model",
									ServedName:     base.ModelID,
									APIPort:        30000,
									AssignedGPUs:   8,
									TensorParallel: 8,
									NNodes:         1,
									Quick:          materialized.Quick,
									TemplateArgs:   materialized.TemplateResidual,
									TemplateEnv:    spec.Env,
								},
							})
							if err != nil {
								t.Fatalf("ResolveLaunch: %v", err)
							}
							if len(launch.Argv) == 0 || launch.Argv[0] != "/model" {
								t.Fatalf("launch argv = %v, want /model first", launch.Argv)
							}
							if tp, ok := deploy.LaunchFlag(launch.Argv, "--tensor-parallel-size"); !ok || tp != "8" {
								t.Fatalf("launch --tensor-parallel-size = %q (%v), want 8", tp, ok)
							}
							tpCount := 0
							for _, a := range launch.Argv {
								if a == "--tensor-parallel-size" {
									tpCount++
								}
							}
							if tpCount != 1 {
								t.Fatalf("launch --tensor-parallel-size count = %d, want 1 (argv=%v)", tpCount, launch.Argv)
							}
							if launch.ShmBytes != 16<<30 || !containsArgumentPair(launch.DockerArgs, "--ulimit", "memlock=-1:-1") {
								t.Fatalf("launch shm=%d docker_args=%v, want 16GiB + --ulimit memlock=-1:-1", launch.ShmBytes, launch.DockerArgs)
							}
							if launch.Env["VLLM_ENGINE_READY_TIMEOUT_S"] != "1800" || launch.EngineStartTimeoutSeconds != 1800 || launch.StartTimeoutSeconds != 1830 || launch.StartTimeoutConflict {
								t.Fatalf("startup budget = (env=%q engine=%d start=%d conflict=%v), want (1800, 1800, 1830, false)",
									launch.Env["VLLM_ENGINE_READY_TIMEOUT_S"], launch.EngineStartTimeoutSeconds, launch.StartTimeoutSeconds, launch.StartTimeoutConflict)
							}
						}
					} else if !slices.ContainsFunc(out.Result.Explain.Rejected, func(r scheduler.Rejected) bool {
						return r.Reason.Code == "placement_rejected" || r.Reason.Code == scheduler.ReasonNoFit
					}) {
						t.Fatalf("expected placement/capacity refusal: %+v", out.Result.Explain)
					}
				})
			}
		})
	}
}
