package seed

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const (
	museGlimmer15NVFP4DraftModelID = "meta-models/muse-glimmer-1.5-30b-nvfp4-assistant"
	museGlimmer15AdaDFlashSpec     = "nvfp4-vllm-nvidia-ada-dflash2"
	museGlimmer15AdaBaseSpec       = "nvfp4-vllm-nvidia-ada"
	museGlimmer15Ada1MSpec         = "nvfp4-vllm-nvidia-ada-1m"
)

func TestMuseGlimmer15NvidiaAdaPlacement(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "ada.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 2 << 40}})
	if err != nil {
		t.Fatal(err)
	}

	for _, specName := range []string{museGlimmer15AdaDFlashSpec, museGlimmer15AdaBaseSpec} {
		model, spec := catalogSpec(t, museGlimmer15ModelID, specName)
		if spec.GPUs.Vendor != "nvidia" || spec.GPUs.CC != "8.9" {
			t.Fatalf("%s: gpus = %+v, want nvidia cc 8.9", specName, spec.GPUs)
		}
		meta, err := json.Marshal(model.ModelConfig)
		if err != nil {
			t.Fatal(err)
		}

		for _, tc := range []struct {
			name    string
			indexes []int
			mib     int64
			fits    bool
		}{
			{name: "1x RTX 4090 24 GiB", indexes: []int{0}, mib: 24564, fits: true},
			{name: "1x RTX 4090 48 GiB", indexes: []int{0}, mib: 49140, fits: true},
			{name: "1x RTX 4080 16 GiB rejected", indexes: []int{0}, mib: 16376, fits: false},
			{name: "2x RTX 4090 24 GiB rejected", indexes: []int{0, 1}, mib: 24564, fits: false},
		} {
			t.Run(specName+"/"+tc.name, func(t *testing.T) {
				gpus := make([]store.GPU, len(tc.indexes))
				cards := make([]deploy.CardFacts, len(tc.indexes))
				for i, idx := range tc.indexes {
					gpus[i] = store.GPU{
						Index:             idx,
						Name:              "NVIDIA GeForce RTX 4090",
						Vendor:            "nvidia",
						ComputeCapability: "8.9",
						MemoryTotal:       tc.mib << 20,
					}
					cards[i] = deploy.CardFacts{Name: gpus[i].Name, MemoryTotalBytes: gpus[i].MemoryTotal}
				}
				node := &store.Node{UUID: "ada-node", GPUVendor: "nvidia", GPUs: gpus, PathUsage: string(paths)}
				materialized, err := deploy.Materialize(deploy.MaterializeInput{
					Engine: spec.Engine, TemplateArgs: spec.Args, Cards: cards,
				})
				if err != nil {
					t.Fatal(err)
				}
				out := (planning.Input{
					Model:              &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
					Node:               node,
					Engine:             spec.Engine,
					Quick:              materialized.Quick,
					GPUIndexes:         tc.indexes,
					RuntimeWeightBytes: spec.RuntimeWeightBytes,
					PlacementResolver:  spec.Placement.Resolver,
				}).Evaluate(st)
				if out.Result.OK != tc.fits || out.PlacementError != nil {
					t.Fatalf("admitted=%v, want %v, result=%+v, placement error=%v", out.Result.OK, tc.fits, out.Result, out.PlacementError)
				}
				if tc.fits {
					if out.Result.Plan == nil || !slices.Equal(out.Result.Plan.GPUIndexes, tc.indexes) {
						t.Fatalf("unexpected plan: %+v", out.Result)
					}
				} else if !slices.ContainsFunc(out.Result.Explain.Rejected, func(r scheduler.Rejected) bool {
					return r.Reason.Code == "placement_rejected" || r.Reason.Code == scheduler.ReasonNoFit
				}) {
					t.Fatalf("expected placement/capacity refusal: %+v", out.Result)
				}
			})
		}
	}

	model1M, spec1M := catalogSpec(t, museGlimmer15ModelID, museGlimmer15Ada1MSpec)
	if spec1M.GPUs.Vendor != "nvidia" || spec1M.GPUs.CC != "8.9" {
		t.Fatalf("%s: gpus = %+v, want nvidia cc 8.9", museGlimmer15Ada1MSpec, spec1M.GPUs)
	}
	if !slices.Contains(spec1M.Args, "1048576") {
		t.Fatalf("%s: expected 1M max-model-len in args: %v", museGlimmer15Ada1MSpec, spec1M.Args)
	}
	meta1M, err := json.Marshal(model1M.ModelConfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		indexes []int
		mib     int64
		fits    bool
		wantTP  int64
	}{
		{name: "2x RTX 4090 24 GiB", indexes: []int{0, 1}, mib: 24564, fits: true, wantTP: 2},
		{name: "1x RTX 4090 48 GiB", indexes: []int{0}, mib: 49140, fits: true, wantTP: 1},
		{name: "1x RTX 4090 24 GiB rejected", indexes: []int{0}, mib: 24564, fits: false},
		{name: "4x RTX 4090 24 GiB rejected", indexes: []int{0, 1, 2, 3}, mib: 24564, fits: false},
	} {
		t.Run(museGlimmer15Ada1MSpec+"/"+tc.name, func(t *testing.T) {
			gpus := make([]store.GPU, len(tc.indexes))
			cards := make([]deploy.CardFacts, len(tc.indexes))
			for i, idx := range tc.indexes {
				gpus[i] = store.GPU{
					Index:             idx,
					Name:              "NVIDIA GeForce RTX 4090",
					Vendor:            "nvidia",
					ComputeCapability: "8.9",
					MemoryTotal:       tc.mib << 20,
				}
				cards[i] = deploy.CardFacts{Name: gpus[i].Name, MemoryTotalBytes: gpus[i].MemoryTotal}
			}
			node := &store.Node{UUID: "ada-1m-node", GPUVendor: "nvidia", GPUs: gpus, PathUsage: string(paths)}
			materialized, err := deploy.Materialize(deploy.MaterializeInput{
				Engine: spec1M.Engine, TemplateArgs: spec1M.Args, Cards: cards,
			})
			if err != nil {
				t.Fatal(err)
			}
			out := (planning.Input{
				Model:              &store.Model{Name: model1M.ModelID, Meta: string(meta1M), WeightBytes: spec1M.WeightBytes},
				Node:               node,
				Engine:             spec1M.Engine,
				Quick:              materialized.Quick,
				GPUIndexes:         tc.indexes,
				RuntimeWeightBytes: spec1M.RuntimeWeightBytes,
				PlacementResolver:  spec1M.Placement.Resolver,
			}).Evaluate(st)
			if out.Result.OK != tc.fits || out.PlacementError != nil {
				t.Fatalf("admitted=%v, want %v, result=%+v, placement error=%v", out.Result.OK, tc.fits, out.Result, out.PlacementError)
			}
			if tc.fits {
				if out.Result.Plan == nil || !slices.Equal(out.Result.Plan.GPUIndexes, tc.indexes) {
					t.Fatalf("unexpected plan: %+v", out.Result)
				}
				if got := out.Placement.Variables["TP_SIZE"]; got != tc.wantTP {
					t.Fatalf("TP_SIZE = %v, want %d", got, tc.wantTP)
				}
			} else if !slices.ContainsFunc(out.Result.Explain.Rejected, func(r scheduler.Rejected) bool {
				return r.Reason.Code == "placement_rejected" || r.Reason.Code == scheduler.ReasonNoFit
			}) {
				t.Fatalf("expected placement/capacity refusal: %+v", out.Result)
			}
		})
	}
}

func TestMuseGlimmer15NvidiaAdaContractAndPatch(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	foundDraft := false
	for _, m := range catalog.Models {
		if m.ModelID == museGlimmer15NVFP4DraftModelID {
			foundDraft = true
			if len(m.Specs) != 0 {
				t.Fatalf("auxiliary draft model %s should declare no specs, got %d", m.ModelID, len(m.Specs))
			}
		}
	}
	if !foundDraft {
		t.Fatalf("missing auxiliary draft model %s in seed catalog", museGlimmer15NVFP4DraftModelID)
	}

	_, dfSpec := catalogSpec(t, museGlimmer15ModelID, museGlimmer15AdaDFlashSpec)
	if dfSpec.Scenario != "latency" {
		t.Fatalf("scenario = %q, want latency", dfSpec.Scenario)
	}
	if dfSpec.Env["PYTORCH_CUDA_ALLOC_CONF"] != "expandable_segments:True" {
		t.Fatalf("PYTORCH_CUDA_ALLOC_CONF = %q", dfSpec.Env["PYTORCH_CUDA_ALLOC_CONF"])
	}
	if len(dfSpec.Components) != 2 || dfSpec.Components[1].Role != "speculative_draft" || dfSpec.Components[1].ModelID != museGlimmer15NVFP4DraftModelID {
		t.Fatalf("unexpected components: %+v", dfSpec.Components)
	}
	argsJoined := strings.Join(dfSpec.Args, " ")
	for _, want := range []string{
		"--no-enable-extensible-kv-cache",
		"--kv-cache-dtype fp8",
		`"method":"dflash"`,
		`"model":"/models/draft"`,
		`"num_speculative_tokens":15`,
		`"cudagraph_capture_sizes":[1,16,32,64]`,
	} {
		if !strings.Contains(argsJoined, want) {
			t.Errorf("%s args missing %s: %v", museGlimmer15AdaDFlashSpec, want, dfSpec.Args)
		}
	}

	for _, specName := range []string{museGlimmer15AdaDFlashSpec, museGlimmer15AdaBaseSpec, museGlimmer15Ada1MSpec} {
		_, spec := catalogSpec(t, museGlimmer15ModelID, specName)
		if len(spec.Assets) != 1 {
			t.Fatalf("%s: assets = %+v, want one patch archive", specName, spec.Assets)
		}
		asset := spec.Assets[0]
		if asset.File != "assets/muse-glimmer-1.5-nvidia-nvfp4-vllm.tar.gz" || asset.UnpackTo != "/opt/gpuworks/muse-glimmer-1.5-nvidia-nvfp4" {
			t.Fatalf("%s: unexpected runtime archive: %+v", specName, asset)
		}
		raw, err := embeddedCatalog.ReadFile(path.Join("catalog/models", museGlimmer15ModelID, asset.File))
		if err != nil {
			t.Fatalf("embedded asset %s: %v", asset.File, err)
		}
		if int64(len(raw)) != asset.SizeBytes {
			t.Fatalf("%s size_bytes = %d, file has %d", asset.File, asset.SizeBytes, len(raw))
		}
		sum := sha256.Sum256(raw)
		if got := hex.EncodeToString(sum[:]); got != asset.SHA256 {
			t.Fatalf("%s sha256 = %s, want %s", asset.File, got, asset.SHA256)
		}
		entries := readGzipTarEntries(t, raw)
		if len(entries) != 6 || len(entries["apply.py"]) == 0 {
			t.Fatalf("expected apply.py and five patches, got %d files", len(entries))
		}
		installer := string(entries["apply.py"])
		for _, file := range []struct {
			name, path, before, after string
		}{
			{
				"muse_glimmer.py.patch",
				"model_executor/models/muse_glimmer.py",
				"f73de3c41551d69d4e9641175c97800098daa1aad7bebcbc06426ddf240eaa11",
				"61a86f5b019deccf3cf43f46e11b7ebd5f39734ef7b67b200f5f3399bf0c46d8",
			},
			{
				"muse_reasoning_parser.py.patch",
				"reasoning/muse_reasoning_parser.py",
				"72fc8cc75a0e1f9ca725231ab2581cb2d5b2a102d3488461732ef342bcf96c10",
				"867010e2eca57d275e1be6075f709f000276ec094124e4f7d0ecb714de2e06b1",
			},
			{
				"muse_glimmer_tool_parser.py.patch",
				"tool_parsers/muse_glimmer_tool_parser.py",
				"f2fcda570ef6df8b12baa8ed7025bb3c778f760614585bb5850591be3dbbde8f",
				"b4287e6e61f35e6d57a3eb0c35e2e99d4367a9c927b2c34227565edcf37a0532",
			},
			{
				"modelopt.py.patch",
				"model_executor/layers/quantization/modelopt.py",
				"2e46ff1b6d0ebfddad304497bbca61a72e61e52714e77802cf0512d1284c78fa",
				"1e2fe8440641e6f450be47d4bb698654f26b66f5cabb3c06b121334a36154cb2",
			},
			{
				"qwen3_dflash.py.patch",
				"model_executor/models/qwen3_dflash.py",
				"ddefcd08b0ad843c7f70ebe6f3e3fd78632ad73f394f231f5045854de369ee42",
				"f6b75546a9d3a03d1a08c9e14ad1f5d3e849f6a108835f6bbd41cd848e39e686",
			},
		} {
			if !strings.Contains(string(entries[file.name]), "--- a/vllm/"+file.path) {
				t.Errorf("%s does not patch %s", file.name, file.path)
			}
			for _, anchor := range []string{file.name, file.path, file.before, file.after} {
				if !strings.Contains(installer, anchor) {
					t.Errorf("installer is missing %q", anchor)
				}
			}
		}
	}
}
