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

func assertAMDGFX1100UserImportMergesCleanly(
	t *testing.T,
	st *store.Store,
	builtinCat inferencecatalog.FlatCatalog,
	parsed inferencecatalog.FlatCatalog,
	wantSpecsByModel map[string][]string,
) {
	t.Helper()
	upstreamRows, err := inferencecatalog.ToFlatStoreModels(builtinCat)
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
	for modelID, wantSpecNames := range wantSpecsByModel {
		gotModel, err := st.InferenceModelByModelID(modelID)
		if err != nil {
			t.Fatalf("InferenceModelByModelID(%q): %v", modelID, err)
		}
		var sawUpstream bool
		seenUser := make(map[string]bool, len(wantSpecNames))
		for _, s := range gotModel.Specs {
			if s.Source == "upstream" {
				sawUpstream = true
			}
			if s.Source == "user" {
				seenUser[s.Name] = true
			}
		}
		if !sawUpstream {
			t.Fatalf("%s: expected upstream specs preserved after user import", modelID)
		}
		for _, name := range wantSpecNames {
			if !seenUser[name] {
				t.Fatalf("%s: imported user spec %q missing after ImportUserInferenceCatalog", modelID, name)
			}
		}
	}
}

func assertPublicAMDImageRefs(t *testing.T, spec inferencecatalog.InferenceSpec) {
	t.Helper()
	if len(spec.ImageSources) == 0 {
		t.Errorf("spec %s must declare public image_sources", spec.Name)
	}
	for _, src := range append([]string{spec.Image}, spec.ImageSources...) {
		if !strings.HasPrefix(src, "quay.io/") && !strings.HasPrefix(src, "swr.") && !strings.HasPrefix(src, "docker.io/") {
			t.Errorf("image ref %q must use a public registry", src)
		}
	}
	for _, forbidden := range []string{"ROCR_VISIBLE_DEVICES", "HIP_VISIBLE_DEVICES", "CUDA_VISIBLE_DEVICES", "AMD_VISIBLE_DEVICES"} {
		if _, exists := spec.Env[forbidden]; exists {
			t.Errorf("spec env must not hardcode %s", forbidden)
		}
	}
}

func TestAMDGfx1100DeepSeekV4CandidateTemplate(t *testing.T) {
	yamlPath := filepath.Join("..", "..", "..", "..", "build", "inference-templates", "amd-gfx1100-deepseek-v4", "deepseek-v4-flash.yaml")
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

	st, err := store.Open(filepath.Join(t.TempDir(), "amd_dsv4.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	assertAMDGFX1100UserImportMergesCleanly(t, st, cat, parsed, map[string][]string{
		"deepseek-ai/deepseek-v4-flash": {
			"iq4xs-llamacpp-amd-gfx1100-4x48g",
			"iq4xs-llamacpp-amd-gfx1100-1x48g-offload",
			"w4a16-vllm-amd-gfx1100-tp4",
		},
		"deepseek-ai/deepseek-v4-flash-0731": {
			"w4a16-vllm-amd-gfx1100-tp4",
		},
	})

	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 4 << 40}})
	if err != nil {
		t.Fatal(err)
	}

	type wantSpec struct {
		engine         string
		imageTag       string
		gpuCount       int
		memMiB         int64
		boundaryMemGiB int64 // minimum whole GiB admitted by both resolver and scheduler
		rejectMemGiB   int64 // highest whole GiB rejected by resolver
		expectTP       int
		wantSubdir     string
	}
	expected := map[string]map[string]wantSpec{
		"deepseek-ai/deepseek-v4-flash": {
			"iq4xs-llamacpp-amd-gfx1100-4x48g": {
				engine:         "callable",
				imageTag:       ":rocm10.0-llama.cpp-b13559-r2",
				gpuCount:       4,
				memMiB:         40960,
				boundaryMemGiB: 44,
				rejectMemGiB:   32,
				expectTP:       1,
				wantSubdir:     "UD-IQ4_XS",
			},
			"iq4xs-llamacpp-amd-gfx1100-1x48g-offload": {
				engine:         "callable",
				imageTag:       ":rocm10.0-llama.cpp-b13559-r2",
				gpuCount:       1,
				memMiB:         44032,
				boundaryMemGiB: 44,
				rejectMemGiB:   32,
				expectTP:       1,
				wantSubdir:     "UD-IQ4_XS",
			},
			"w4a16-vllm-amd-gfx1100-tp4": {
				engine:         "vllm",
				imageTag:       ":rocm10.0-vllm0.33.0-r2",
				gpuCount:       4,
				memMiB:         40960,
				boundaryMemGiB: 45,
				rejectMemGiB:   44,
				expectTP:       4,
			},
		},
		"deepseek-ai/deepseek-v4-flash-0731": {
			"w4a16-vllm-amd-gfx1100-tp4": {
				engine:         "vllm",
				imageTag:       ":rocm10.0-vllm0.33.0-r2",
				gpuCount:       4,
				memMiB:         42496,
				boundaryMemGiB: 47,
				rejectMemGiB:   45, // ECC-reduced ~44.8 GiB card cleanly refused by resolver
				expectTP:       4,
			},
		},
	}

	for _, imported := range parsed.Models {
		wantSpecs, ok := expected[imported.ModelID]
		if !ok {
			t.Fatalf("unexpected model_id %q", imported.ModelID)
		}
		base, ok := builtinByID[imported.ModelID]
		if !ok {
			t.Fatalf("built-in catalog missing model %q", imported.ModelID)
		}
		if len(imported.Specs) != len(wantSpecs) {
			t.Fatalf("%s: got %d specs, want %d", imported.ModelID, len(imported.Specs), len(wantSpecs))
		}
		meta, err := json.Marshal(base.ModelConfig)
		if err != nil {
			t.Fatal(err)
		}

		for _, spec := range imported.Specs {
			want, ok := wantSpecs[spec.Name]
			if !ok {
				t.Fatalf("%s: unexpected spec %q", imported.ModelID, spec.Name)
			}
			t.Run(imported.ModelID+"/"+spec.Name, func(t *testing.T) {
				if spec.Engine != want.engine {
					t.Errorf("engine = %q, want %q", spec.Engine, want.engine)
				}
				if !strings.HasSuffix(spec.Image, want.imageTag) {
					t.Errorf("image = %q, want suffix %q", spec.Image, want.imageTag)
				}
				assertPublicAMDImageRefs(t, spec)
				if len(spec.Weights.Sources) < 2 {
					t.Errorf("weights sources len = %d, want >= 2 (ModelScope + HuggingFace)", len(spec.Weights.Sources))
				}
				if want.wantSubdir != "" {
					for _, src := range spec.Weights.Sources {
						if src.Subfolder != want.wantSubdir {
							t.Errorf("weight source %s subfolder = %q, want %q", src.Provider, src.Subfolder, want.wantSubdir)
						}
					}
					if !slices.Equal(spec.Entrypoint, []string{"llama-server"}) {
						t.Errorf("entrypoint = %v, want [llama-server]", spec.Entrypoint)
					}
					if !containsArgumentPair(spec.Args, "-m", "${GPUWORKS_MODEL_PATH}/UD-IQ4_XS/DeepSeek-V4-Flash-UD-IQ4_XS-00001-of-00004.gguf") {
						t.Errorf("llama-server args missing -m UD-IQ4_XS shard 1: %v", spec.Args)
					}
				} else {
					for _, pair := range [][2]string{
						{"--tensor-parallel-size", "4"},
						{"--max-model-len", "32768"},
						{"--gpu-memory-utilization", "0.9"},
						{"--block-size", "256"},
						{"--tokenizer-mode", "deepseek_v4"},
						{"--tool-call-parser", "deepseek_v4"},
						{"--reasoning-parser", "deepseek_v4"},
					} {
						if !containsArgumentPair(spec.Args, pair[0], pair[1]) {
							t.Errorf("vLLM args missing %s %s: %v", pair[0], pair[1], spec.Args)
						}
					}
				}

				pred := chipmatch.Predicate{
					Vendor: spec.GPUs.Vendor,
					CC:     spec.GPUs.CC,
					Name:   spec.GPUs.Name,
					ArchID: spec.GPUs.ArchID,
				}
				for _, tc := range []struct {
					vendor string
					card   string
					arch   string
					match  bool
				}{
					{accelerator.VendorAMD, "AMD Radeon PRO W7800 48GB", "gfx1100", true},
					{accelerator.VendorAMD, "AMD Radeon PRO W7900D", "gfx1100", true},
					{accelerator.VendorAMD, "AMD Radeon AI PRO R9700", "gfx1201", false},
					{accelerator.VendorNVIDIA, "RTX 4090", "gfx1100", false},
				} {
					gpu := chipmatch.ReportedGPU(accelerator.NormalizeGPUName(tc.card), tc.vendor, tc.arch, "")
					if got := chipmatch.Evaluate(gpu, pred).Matched; got != tc.match {
						t.Errorf("chipmatch(%s, %s, %s) = %v, want %v", tc.vendor, tc.card, tc.arch, got, tc.match)
					}
				}

				names := make([]string, want.gpuCount)
				mems := make([]float64, want.gpuCount)
				for i := range want.gpuCount {
					names[i], mems[i] = "AMD Radeon PRO W7800 48GB", float64(want.boundaryMemGiB)
				}
				okRes, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
					Count:        want.gpuCount,
					NNodes:       1,
					Vendor:       accelerator.VendorAMD,
					Names:        names,
					MemoriesGiB:  mems,
					MinMemoryGiB: float64(want.boundaryMemGiB),
				})
				if err != nil || okRes.Reason != "" {
					t.Fatalf("resolve(%dx%dGiB) = %+v, err=%v", want.gpuCount, want.boundaryMemGiB, okRes, err)
				}
				if okRes.GPUMemoryMiBPerDevice != want.memMiB {
					t.Errorf("gpu_memory_mib_per_device = %d, want %d", okRes.GPUMemoryMiBPerDevice, want.memMiB)
				}

				for _, bad := range []struct {
					count, nnodes int
					memGiB        float64
				}{
					{count: 2, nnodes: 1, memGiB: 48},
					{count: want.gpuCount, nnodes: 1, memGiB: float64(want.rejectMemGiB)},
					{count: want.gpuCount, nnodes: 2, memGiB: 48},
				} {
					bNames := make([]string, bad.count)
					bMems := make([]float64, bad.count)
					for i := range bNames {
						bNames[i], bMems[i] = "AMD Radeon PRO W7800 48GB", bad.memGiB
					}
					r, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
						Count:        bad.count,
						NNodes:       bad.nnodes,
						Vendor:       accelerator.VendorAMD,
						Names:        bNames,
						MemoriesGiB:  bMems,
						MinMemoryGiB: bad.memGiB,
					})
					if err != nil {
						t.Fatalf("resolve(%+v) error: %v", bad, err)
					}
					if r.Reason == "" {
						t.Errorf("resolve(%+v) unexpectedly accepted", bad)
					}
				}

				eng, err := deploy.SelectEngine(spec.Engine)
				if err != nil {
					t.Fatal(err)
				}
				manualIdx := make([]int, want.gpuCount)
				for i := range want.gpuCount {
					manualIdx[i] = i
				}
				evalCases := []struct {
					name   string
					count  int
					manual []int
					memGiB int64
					fits   bool
				}{
					{name: "auto_48GiB", count: want.gpuCount, memGiB: 48, fits: true},
					{name: "auto_boundary_mem", count: want.gpuCount, memGiB: want.boundaryMemGiB, fits: true},
					{name: "manual_target", count: want.gpuCount, manual: manualIdx, memGiB: 48, fits: true},
					{name: "wrong_count_2_manual", count: 2, manual: []int{0, 1}, memGiB: 48, fits: false},
					{name: "too_small_mem", count: want.gpuCount, memGiB: want.rejectMemGiB, fits: false},
				}
				if want.gpuCount == 4 {
					evalCases = append(evalCases, struct {
						name   string
						count  int
						manual []int
						memGiB int64
						fits   bool
					}{name: "auto_2_cards_rejected", count: 2, memGiB: 48, fits: false})
				}

				for _, tc := range evalCases {
					t.Run(tc.name, func(t *testing.T) {
						gpus := make([]store.GPU, tc.count)
						cards := make([]deploy.CardFacts, tc.count)
						for i := range tc.count {
							gpus[i] = store.GPU{
								Index:       i,
								Name:        "AMD Radeon PRO W7800 48GB",
								Vendor:      accelerator.VendorAMD,
								ArchID:      "gfx1100",
								MemoryTotal: tc.memGiB << 30,
							}
							cards[i] = deploy.CardFacts{Name: gpus[i].Name, MemoryTotalBytes: gpus[i].MemoryTotal}
						}
						node := &store.Node{
							UUID:          "amd-gfx1100-node",
							OS:            "linux",
							Arch:          "amd64",
							RuntimeDriver: accelerator.RuntimeDocker,
							GPUVendor:     accelerator.VendorAMD,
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
						if !tc.fits {
							if !slices.ContainsFunc(out.Result.Explain.Rejected, func(r scheduler.Rejected) bool {
								return r.Reason.Code == "placement_rejected" || r.Reason.Code == scheduler.ReasonNoFit
							}) {
								t.Fatalf("expected placement/capacity refusal: %+v", out.Result.Explain)
							}
							return
						}
						if out.Result.Plan == nil || len(out.Result.Plan.GPUIndexes) != want.gpuCount {
							t.Fatalf("unexpected plan: %+v", out.Result.Plan)
						}
						if want.engine == "vllm" && out.Result.Plan.TP != want.expectTP {
							t.Fatalf("plan TP = %d, want %d", out.Result.Plan.TP, want.expectTP)
						}
						if !out.Breakdown.Fits {
							t.Fatalf("breakdown.Fits = false: %+v", out.Breakdown)
						}
						if want.engine == "vllm" {
							if out.Breakdown.EstimatedKVTokens < 32768 {
								t.Fatalf("EstimatedKVTokens = %d, want >= 32768 (breakdown=%+v)", out.Breakdown.EstimatedKVTokens, out.Breakdown)
							}
							for _, w := range out.Warnings {
								if w.Code == messages.WarningPlanningKVBelowContext {
									t.Fatalf("unexpected KV-below-context warning: %+v", w)
								}
							}
						}
						if tc.name == "auto_48GiB" {
							launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
								Engine:                   eng,
								Image:                    spec.Image,
								Entrypoint:               spec.Entrypoint,
								APIContract:              spec.API,
								TemplateShmBytes:         spec.ShmBytes,
								TemplateMemlockUnlimited: spec.MemlockUnlimited,
								TemplateStartTimeoutSec:  spec.StartTimeoutSec,
								Params: deploy.Params{
									Vendor:         accelerator.VendorAMD,
									ArchID:         "gfx1100",
									ModelType:      base.ModelConfig.ModelType,
									RuntimeDriver:  accelerator.RuntimeDocker,
									ModelPath:      "/model",
									ServedName:     base.ModelID,
									Host:           "127.0.0.1",
									APIPort:        30000,
									AssignedGPUs:   want.gpuCount,
									TensorParallel: want.expectTP,
									NNodes:         1,
									Quick:          materialized.Quick,
									TemplateArgs:   materialized.TemplateResidual,
									TemplateEnv:    spec.Env,
								},
							})
							if err != nil {
								t.Fatalf("ResolveLaunch: %v", err)
							}
							if want.engine == "vllm" {
								if kv, ok := deploy.LaunchFlag(launch.Argv, "--kv-cache-dtype"); ok {
									t.Fatalf("gfx1100 vLLM launch unexpectedly injected --kv-cache-dtype %q (argv=%v)", kv, launch.Argv)
								}
								if tp, ok := deploy.LaunchFlag(launch.Argv, "--tensor-parallel-size"); !ok || tp != "4" {
									t.Fatalf("launch --tensor-parallel-size = %q (%v), want 4", tp, ok)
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
								if launch.ShmBytes != 16<<30 {
									t.Fatalf("launch ShmBytes = %d, want 16 GiB", launch.ShmBytes)
								}
								if launch.Env["VLLM_ENGINE_READY_TIMEOUT_S"] != "1770" || launch.StartTimeoutSeconds != 1800 {
									t.Fatalf("startup budget = (env=%q start=%d), want (1770, 1800)", launch.Env["VLLM_ENGINE_READY_TIMEOUT_S"], launch.StartTimeoutSeconds)
								}
							} else {
								for _, tok := range launch.Argv {
									if strings.Contains(tok, "${GPUWORKS_") {
										t.Fatalf("unexpanded placeholder in callable argv: %v", launch.Argv)
									}
								}
								if !containsArgumentPair(launch.Argv, "-m", "/model/UD-IQ4_XS/DeepSeek-V4-Flash-UD-IQ4_XS-00001-of-00004.gguf") {
									t.Fatalf("callable argv missing expanded -m path: %v", launch.Argv)
								}
								if !containsArgumentPair(launch.Argv, "--port", "30000") {
									t.Fatalf("callable argv missing expanded --port: %v", launch.Argv)
								}
							}
						}
					})
				}
			})
		}
	}
}

func TestAMDGfx1100Qwen38CandidateTemplate(t *testing.T) {
	yamlPath := filepath.Join("..", "..", "..", "..", "build", "inference-templates", "amd-gfx1100", "qwen3.8-27b.yaml")
	raw, err := os.ReadFile(yamlPath)
	if err != nil {
		t.Fatalf("read candidate template: %v", err)
	}
	parsed, err := inferencecatalog.ParseYAML(raw)
	if err != nil {
		t.Fatalf("ParseYAML(%s): %v", yamlPath, err)
	}
	if len(parsed.Models) != 1 || parsed.Models[0].ModelID != "qwen/qwen3.8-27b" {
		t.Fatalf("unexpected parsed models: %+v", parsed.Models)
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
	base, ok := builtinByID["qwen/qwen3.8-27b"]
	if !ok {
		t.Fatal("built-in catalog missing qwen/qwen3.8-27b")
	}
	meta, err := json.Marshal(base.ModelConfig)
	if err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "amd_qwen38.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	assertAMDGFX1100UserImportMergesCleanly(t, st, cat, parsed, map[string][]string{
		"qwen/qwen3.8-27b": {
			"int4-vllm-amd-gfx1100-mtp",
			"bf16-vllm-amd-gfx1100-tp2",
		},
	})

	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 4 << 40}})
	if err != nil {
		t.Fatal(err)
	}

	wantSpecs := map[string]struct {
		gpuCount   int
		memMiB     int64
		expectTP   int
		minKVToken int
		wantPairs  [][2]string
	}{
		"int4-vllm-amd-gfx1100-mtp": {
			gpuCount:   1,
			memMiB:     32768,
			expectTP:   1,
			minKVToken: 32768,
			wantPairs: [][2]string{
				{"--attention-backend", "TRITON_ATTN"},
				{"--speculative-config", `{"method":"mtp","num_speculative_tokens":3}`},
			},
		},
		"bf16-vllm-amd-gfx1100-tp2": {
			gpuCount:   2,
			memMiB:     32768,
			expectTP:   2,
			minKVToken: 65536,
			wantPairs: [][2]string{
				{"--tensor-parallel-size", "2"},
				{"--max-model-len", "65536"},
				{"--mm-encoder-tp-mode", "data"},
			},
		},
	}
	if len(parsed.Models[0].Specs) != len(wantSpecs) {
		t.Fatalf("got %d specs, want %d", len(parsed.Models[0].Specs), len(wantSpecs))
	}

	eng, err := deploy.SelectEngine(deploy.EngineVLLM)
	if err != nil {
		t.Fatal(err)
	}

	for _, spec := range parsed.Models[0].Specs {
		want, ok := wantSpecs[spec.Name]
		if !ok {
			t.Fatalf("unexpected spec %q", spec.Name)
		}
		t.Run(spec.Name, func(t *testing.T) {
			if spec.Engine != "vllm" {
				t.Errorf("engine = %q, want vllm", spec.Engine)
			}
			if !strings.HasSuffix(spec.Image, ":rocm10.0-vllm0.33.0-r2") {
				t.Errorf("image = %q, want rocm10.0-vllm0.33.0-r2", spec.Image)
			}
			assertPublicAMDImageRefs(t, spec)
			for _, pair := range append([][2]string{
				{"--tool-call-parser", "qwen3_coder"},
				{"--reasoning-parser", "qwen3"},
			}, want.wantPairs...) {
				if !containsArgumentPair(spec.Args, pair[0], pair[1]) {
					t.Errorf("args missing %s %s: %v", pair[0], pair[1], spec.Args)
				}
			}

			pred := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, ArchID: spec.GPUs.ArchID}
			if !chipmatch.Evaluate(chipmatch.ReportedGPU("AMD Radeon PRO W7800 48GB", accelerator.VendorAMD, "gfx1100", ""), pred).Matched {
				t.Errorf("expected gfx1100 W7800 match")
			}
			if chipmatch.Evaluate(chipmatch.ReportedGPU("AMD Radeon AI PRO R9700", accelerator.VendorAMD, "gfx1201", ""), pred).Matched {
				t.Errorf("unexpected gfx1201 R9700 match")
			}

			names := make([]string, want.gpuCount)
			mems := make([]float64, want.gpuCount)
			for i := range want.gpuCount {
				names[i], mems[i] = "AMD Radeon PRO W7800 48GB", 44
			}
			okRes, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
				Count:        want.gpuCount,
				NNodes:       1,
				Vendor:       accelerator.VendorAMD,
				Names:        names,
				MemoriesGiB:  mems,
				MinMemoryGiB: 44,
			})
			if err != nil || okRes.Reason != "" {
				t.Fatalf("resolve(%dx44GiB) = %+v, err=%v", want.gpuCount, okRes, err)
			}
			if okRes.GPUMemoryMiBPerDevice != want.memMiB {
				t.Errorf("gpu_memory_mib_per_device = %d, want %d", okRes.GPUMemoryMiBPerDevice, want.memMiB)
			}
			multiNodeRes, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
				Count:        want.gpuCount,
				NNodes:       2,
				Vendor:       accelerator.VendorAMD,
				Names:        names,
				MemoriesGiB:  mems,
				MinMemoryGiB: 48,
			})
			if err != nil || multiNodeRes.Reason == "" {
				t.Fatalf("resolve(nnodes=2) = %+v, err=%v; want rejection", multiNodeRes, err)
			}

			manualIdx := make([]int, want.gpuCount)
			for i := range want.gpuCount {
				manualIdx[i] = i
			}
			evalCases := []struct {
				name   string
				count  int
				manual []int
				memGiB int64
				fits   bool
			}{
				{name: "auto_48GiB", count: want.gpuCount, memGiB: 48, fits: true},
				{name: "auto_44GiB_boundary", count: want.gpuCount, memGiB: 44, fits: true},
				{name: "manual_target", count: want.gpuCount, manual: manualIdx, memGiB: 48, fits: true},
				{name: "wrong_count_4_manual", count: 4, manual: []int{0, 1, 2, 3}, memGiB: 48, fits: false},
				{name: "too_small_32GiB", count: want.gpuCount, memGiB: 32, fits: false},
			}
			if want.gpuCount == 2 {
				evalCases = append(evalCases, struct {
					name   string
					count  int
					manual []int
					memGiB int64
					fits   bool
				}{name: "auto_1_card_rejected", count: 1, memGiB: 48, fits: false})
			}

			for _, tc := range evalCases {
				t.Run(tc.name, func(t *testing.T) {
					gpus := make([]store.GPU, tc.count)
					cards := make([]deploy.CardFacts, tc.count)
					for i := range tc.count {
						gpus[i] = store.GPU{
							Index:       i,
							Name:        "AMD Radeon PRO W7800 48GB",
							Vendor:      accelerator.VendorAMD,
							ArchID:      "gfx1100",
							MemoryTotal: tc.memGiB << 30,
						}
						cards[i] = deploy.CardFacts{Name: gpus[i].Name, MemoryTotalBytes: gpus[i].MemoryTotal}
					}
					node := &store.Node{
						UUID:          "amd-gfx1100-qwen38-node",
						OS:            "linux",
						Arch:          "amd64",
						RuntimeDriver: accelerator.RuntimeDocker,
						GPUVendor:     accelerator.VendorAMD,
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
					if !tc.fits {
						if !slices.ContainsFunc(out.Result.Explain.Rejected, func(r scheduler.Rejected) bool {
							return r.Reason.Code == "placement_rejected" || r.Reason.Code == scheduler.ReasonNoFit
						}) {
							t.Fatalf("expected placement/capacity refusal: %+v", out.Result.Explain)
						}
						return
					}
					if out.Result.Plan == nil || out.Result.Plan.TP != want.expectTP || len(out.Result.Plan.GPUIndexes) != want.gpuCount {
						t.Fatalf("unexpected plan: %+v", out.Result.Plan)
					}
					if !out.Breakdown.Fits || out.Breakdown.EstimatedKVTokens < want.minKVToken {
						t.Fatalf("breakdown insufficient: %+v", out.Breakdown)
					}
					for _, w := range out.Warnings {
						if w.Code == messages.WarningPlanningKVBelowContext {
							t.Fatalf("unexpected KV-below-context warning: %+v", w)
						}
					}
					if tc.name == "auto_48GiB" {
						launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
							Engine:                  eng,
							Image:                   spec.Image,
							Entrypoint:              spec.Entrypoint,
							APIContract:             spec.API,
							TemplateShmBytes:        spec.ShmBytes,
							TemplateStartTimeoutSec: spec.StartTimeoutSec,
							Params: deploy.Params{
								Vendor:         accelerator.VendorAMD,
								ArchID:         "gfx1100",
								ModelType:      base.ModelConfig.ModelType,
								RuntimeDriver:  accelerator.RuntimeDocker,
								ModelPath:      "/model",
								ServedName:     base.ModelID,
								APIPort:        30000,
								AssignedGPUs:   want.gpuCount,
								TensorParallel: want.expectTP,
								NNodes:         1,
								Quick:          materialized.Quick,
								TemplateArgs:   materialized.TemplateResidual,
								TemplateEnv:    spec.Env,
							},
						})
						if err != nil {
							t.Fatalf("ResolveLaunch: %v", err)
						}
						if launch.ShmBytes != 16<<30 {
							t.Fatalf("launch ShmBytes = %d, want 16 GiB", launch.ShmBytes)
						}
						for _, pair := range want.wantPairs {
							if pair[0] == "--tensor-parallel-size" {
								if tp, ok := deploy.LaunchFlag(launch.Argv, "--tensor-parallel-size"); !ok || tp != pair[1] {
									t.Fatalf("launch --tensor-parallel-size = %q (%v), want %s", tp, ok, pair[1])
								}
								continue
							}
							if !containsArgumentPair(launch.Argv, pair[0], pair[1]) {
								t.Fatalf("launch argv missing %s %s: %v", pair[0], pair[1], launch.Argv)
							}
						}
					}
				})
			}
		})
	}
}
