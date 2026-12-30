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

	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 4 << 40}})
	if err != nil {
		t.Fatal(err)
	}

	type wantSpec struct {
		engine     string
		imageTag   string
		gpuCount   int
		memMiB     int64
		expectTP   int
		wantSubdir string
	}
	expected := map[string]map[string]wantSpec{
		"deepseek-ai/deepseek-v4-flash": {
			"iq4xs-llamacpp-amd-gfx1100-4x48g": {
				engine:     "callable",
				imageTag:   ":rocm10.0-llama.cpp-b13559-r2",
				gpuCount:   4,
				memMiB:     40960,
				expectTP:   1,
				wantSubdir: "UD-IQ4_XS",
			},
			"iq4xs-llamacpp-amd-gfx1100-1x48g-offload": {
				engine:     "callable",
				imageTag:   ":rocm10.0-llama.cpp-b13559-r2",
				gpuCount:   1,
				memMiB:     46080,
				expectTP:   1,
				wantSubdir: "UD-IQ4_XS",
			},
			"w4a16-vllm-amd-gfx1100-tp4": {
				engine:   "vllm",
				imageTag: ":rocm10.0-vllm0.33.0-r2",
				gpuCount: 4,
				memMiB:   40960,
				expectTP: 4,
			},
		},
		"deepseek-ai/deepseek-v4-flash-0731": {
			"w4a16-vllm-amd-gfx1100-tp4": {
				engine:   "vllm",
				imageTag: ":rocm10.0-vllm0.33.0-r2",
				gpuCount: 4,
				memMiB:   42496,
				expectTP: 4,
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
				if len(spec.ImageSources) == 0 {
					t.Errorf("spec %s must declare public image_sources", spec.Name)
				}
				for _, src := range append([]string{spec.Image}, spec.ImageSources...) {
					if !strings.HasPrefix(src, "quay.io/") && !strings.HasPrefix(src, "swr.") && !strings.HasPrefix(src, "docker.io/") {
						t.Errorf("image ref %q must use a public registry", src)
					}
				}
				for _, forbidden := range []string{"ROCR_VISIBLE_DEVICES", "HIP_VISIBLE_DEVICES", "CUDA_VISIBLE_DEVICES"} {
					if _, exists := spec.Env[forbidden]; exists {
						t.Errorf("spec env must not hardcode %s", forbidden)
					}
				}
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

				// Verify AMD gfx1100 arch predicate matches W7800/W7900D and rejects gfx1201/NVIDIA.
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

				// Verify Starlark placement resolver accepts target topology and rejects mismatches.
				names := make([]string, want.gpuCount)
				mems := make([]float64, want.gpuCount)
				for i := range want.gpuCount {
					names[i], mems[i] = "AMD Radeon PRO W7800 48GB", 48
				}
				okRes, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
					Count:        want.gpuCount,
					NNodes:       1,
					Vendor:       accelerator.VendorAMD,
					Names:        names,
					MemoriesGiB:  mems,
					MinMemoryGiB: 48,
				})
				if err != nil || okRes.Reason != "" {
					t.Fatalf("resolve(%dx48GiB) = %+v, err=%v", want.gpuCount, okRes, err)
				}
				if okRes.GPUMemoryMiBPerDevice != want.memMiB {
					t.Errorf("gpu_memory_mib_per_device = %d, want %d", okRes.GPUMemoryMiBPerDevice, want.memMiB)
				}

				badCases := []struct {
					count, nnodes int
					memGiB        float64
				}{
					{count: 2, nnodes: 1, memGiB: 48},
					{count: want.gpuCount, nnodes: 1, memGiB: 32},
					{count: want.gpuCount, nnodes: 2, memGiB: 48},
				}
				for _, bad := range badCases {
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

				// Full deploy.Materialize + planning.Input.Evaluate check.
				manualIdx := make([]int, want.gpuCount)
				for i := range want.gpuCount {
					manualIdx[i] = i
				}
				for _, tc := range []struct {
					name   string
					count  int
					manual []int
					memGiB int64
					fits   bool
				}{
					{name: "auto_target", count: want.gpuCount, memGiB: 48, fits: true},
					{name: "manual_target", count: want.gpuCount, manual: manualIdx, memGiB: 48, fits: true},
					{name: "wrong_count_2_manual", count: 2, manual: []int{0, 1}, memGiB: 48, fits: false},
					{name: "too_small_32GiB", count: want.gpuCount, memGiB: 32, fits: false},
				} {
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
						if tc.fits {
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

	cat, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	var base inferencecatalog.InferenceModel
	for _, m := range cat.Models {
		if m.ModelID == "qwen/qwen3.8-27b" {
			base = m
			break
		}
	}
	if base.ModelID == "" {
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

	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 4 << 40}})
	if err != nil {
		t.Fatal(err)
	}

	wantSpecs := map[string]struct {
		gpuCount   int
		memMiB     int64
		expectTP   int
		minKVToken int
	}{
		"int4-vllm-amd-gfx1100-mtp": {gpuCount: 1, memMiB: 40960, expectTP: 1, minKVToken: 32768},
		"bf16-vllm-amd-gfx1100-tp2": {gpuCount: 2, memMiB: 32768, expectTP: 2, minKVToken: 65536},
	}
	if len(parsed.Models[0].Specs) != len(wantSpecs) {
		t.Fatalf("got %d specs, want %d", len(parsed.Models[0].Specs), len(wantSpecs))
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
			if len(spec.ImageSources) == 0 {
				t.Errorf("spec %s must declare public image_sources", spec.Name)
			}
			for _, forbidden := range []string{"ROCR_VISIBLE_DEVICES", "HIP_VISIBLE_DEVICES", "CUDA_VISIBLE_DEVICES"} {
				if _, exists := spec.Env[forbidden]; exists {
					t.Errorf("spec env must not hardcode %s", forbidden)
				}
			}
			for _, pair := range [][2]string{
				{"--tool-call-parser", "qwen3_coder"},
				{"--reasoning-parser", "qwen3"},
			} {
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

			manualIdx := make([]int, want.gpuCount)
			for i := range want.gpuCount {
				manualIdx[i] = i
			}
			for _, tc := range []struct {
				name   string
				count  int
				manual []int
				memGiB int64
				fits   bool
			}{
				{name: "auto_target", count: want.gpuCount, memGiB: 48, fits: true},
				{name: "manual_target", count: want.gpuCount, manual: manualIdx, memGiB: 48, fits: true},
				{name: "wrong_count_4_manual", count: 4, manual: []int{0, 1, 2, 3}, memGiB: 48, fits: false},
				{name: "too_small_32GiB", count: want.gpuCount, memGiB: 32, fits: false},
			} {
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
					if tc.fits {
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
