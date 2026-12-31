package seed

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestBuiltinQwen38MetaXN260Profiles(t *testing.T) {
	wantSpecs := []struct {
		name     string
		scenario string
		maxSeqs  string
		mtpSpec  string
	}{
		{
			name:     "w8a8-vllm-metax-n260",
			scenario: "balanced",
			maxSeqs:  "32",
			mtpSpec:  `{"method":"mtp","num_speculative_tokens":3}`,
		},
		{
			name:     "w8a8-vllm-metax-n260-latency",
			scenario: "latency",
			maxSeqs:  "16",
			mtpSpec:  `{"method":"mtp","num_speculative_tokens":4}`,
		},
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "metax_n260.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 2 << 40}})
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range wantSpecs {
		t.Run(want.name, func(t *testing.T) {
			model, spec := catalogSpec(t, "qwen/qwen3.8-27b", want.name)
			if spec.Engine != "vllm" {
				t.Errorf("engine = %q, want vllm", spec.Engine)
			}
			if spec.Scenario != want.scenario {
				t.Errorf("scenario = %q, want %q", spec.Scenario, want.scenario)
			}
			if spec.Weights.Quantization != "w8a8" {
				t.Errorf("quantization = %q, want w8a8", spec.Weights.Quantization)
			}
			if !strings.HasSuffix(spec.Image, ":maca3.9.0-vllm0.32.0-r1") {
				t.Errorf("image = %q, want maca3.9.0-vllm0.32.0-r1", spec.Image)
			}
			if len(spec.ImageSources) == 0 {
				t.Errorf("uncatalogued runner image %s must declare public image_sources", spec.Image)
			}
			if !slices.Equal(spec.Entrypoint, []string{"/opt/conda/bin/vllm", "serve"}) {
				t.Errorf("entrypoint = %v, want [/opt/conda/bin/vllm serve]", spec.Entrypoint)
			}
			// Card selection env belongs solely to the agent's device grant.
			for _, forbidden := range []string{"MACA_VISIBLE_DEVICES", "CUDA_VISIBLE_DEVICES"} {
				if _, ok := spec.Env[forbidden]; ok {
					t.Errorf("spec env must not set %s", forbidden)
				}
			}
			for k, v := range map[string]string{
				"METAX_W8A8_LMHEAD":                    "1",
				"MCCL_P2P_LL_THRESHOLD":                "524288",
				"VLLM_USE_V2_MODEL_RUNNER":             "1",
				"VLLM_METAX_DISABLE_ASYNC_OUTPUT":      "0",
				"VLLM_METAX_ENABLE_MRV2_HWQ_BALANCING": "1",
				"OMP_NUM_THREADS":                      "4",
			} {
				if spec.Env[k] != v {
					t.Errorf("env[%s] = %q, want %q", k, spec.Env[k], v)
				}
			}
			if !containsArgumentPair(spec.Args, "--max-num-seqs", want.maxSeqs) {
				t.Errorf("args missing --max-num-seqs %s: %v", want.maxSeqs, spec.Args)
			}
			if !containsArgumentPair(spec.Args, "--speculative-config", want.mtpSpec) {
				t.Errorf("args missing --speculative-config %s: %v", want.mtpSpec, spec.Args)
			}

			// Hardware predicate matches normalized and branded N260/MXN260 names, rejects others.
			if spec.GPUs.Vendor != accelerator.VendorMetaX {
				t.Fatalf("gpus = %+v, want vendor=%s", spec.GPUs, accelerator.VendorMetaX)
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
				match  bool
			}{
				{accelerator.VendorMetaX, "N260", true},
				{accelerator.VendorMetaX, "MetaX N260", true},
				{accelerator.VendorMetaX, "MXN260", true},
				{accelerator.VendorMetaX, "MetaX MXN260", true},
				{accelerator.VendorMetaX, "MXC550", false},
				{accelerator.VendorNVIDIA, "N260", false},
			} {
				gpu := chipmatch.ReportedGPU(accelerator.NormalizeGPUName(tc.card), tc.vendor, "", "")
				if got := chipmatch.Evaluate(gpu, pred).Matched; got != tc.match {
					t.Errorf("chipmatch(%s, %s) = %v, want %v", tc.vendor, tc.card, got, tc.match)
				}
			}

			// Placement resolver accepts 2x 64 GiB N260 on one node with non-KV startup footprint
			// and rejects other topologies.
			res, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
				Count:        2,
				NNodes:       1,
				Vendor:       accelerator.VendorMetaX,
				Names:        []string{"MXN260", "MXN260"},
				MemoriesGiB:  []float64{64, 64},
				MinMemoryGiB: 64,
			})
			if err != nil {
				t.Fatalf("placement(2x64GiB) error: %v", err)
			}
			if res.Reason != "" {
				t.Fatalf("placement(2x64GiB) rejected: %s", res.Reason)
			}
			if res.GPUMemoryMiBPerDevice != 27000 {
				t.Errorf("gpu_memory_mib_per_device = %d, want 27000", res.GPUMemoryMiBPerDevice)
			}

			meta, err := json.Marshal(model.ModelConfig)
			if err != nil {
				t.Fatal(err)
			}

			// Full Materialize + planning.Input.Evaluate check (automatic and manual 2x 64 GiB N260).
			for _, tc := range []struct {
				name   string
				count  int
				manual []int
				memGiB int64
				fits   bool
			}{
				{name: "auto 2x64GiB N260", count: 2, memGiB: 64, fits: true},
				{name: "manual 2x64GiB N260", count: 2, manual: []int{0, 1}, memGiB: 64, fits: true},
				{name: "1x64GiB N260 rejected", count: 1, memGiB: 64, fits: false},
				{name: "2x48GiB N260 rejected", count: 2, memGiB: 48, fits: false},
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
						UUID:          "metax-n260-node",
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
						Model:              &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
						Node:               node,
						Engine:             spec.Engine,
						Quick:              materialized.Quick,
						GPUIndexes:         tc.manual,
						RuntimeWeightBytes: spec.RuntimeWeightBytes,
						KVBytesPerToken:    model.KVBytesPerToken[spec.Engine],
						PlacementResolver:  spec.Placement.Resolver,
					}).Evaluate(st)
					if out.Result.OK != tc.fits || out.PlacementError != nil {
						t.Fatalf("admitted=%v, want %v; result=%+v; placement_err=%v", out.Result.OK, tc.fits, out.Result, out.PlacementError)
					}
					if tc.fits {
						if out.Result.Plan == nil || out.Result.Plan.TP != 2 || len(out.Result.Plan.GPUIndexes) != 2 {
							t.Fatalf("unexpected plan: %+v", out.Result.Plan)
						}
						if !out.Breakdown.Fits {
							t.Fatalf("breakdown.Fits = false: %+v", out.Breakdown)
						}
						// At 0.90 utilization on 2x 64 GiB with 27,000 MiB non-KV footprint/card,
						// ~62.4 GiB total KV pool remains (~1,023K tokens at 64 KiB/tok), well above 128K.
						if out.Breakdown.EstimatedKVTokens < 131072 {
							t.Fatalf("EstimatedKVTokens = %d, want >= 131072 (breakdown=%+v)", out.Breakdown.EstimatedKVTokens, out.Breakdown)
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

			for _, bad := range []struct {
				count, nnodes int
				memGiB        float64
			}{
				{count: 1, nnodes: 1, memGiB: 64},
				{count: 4, nnodes: 1, memGiB: 64},
				{count: 2, nnodes: 2, memGiB: 64},
				{count: 2, nnodes: 1, memGiB: 48},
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
					t.Fatalf("placement(%+v) error: %v", bad, err)
				}
				if r.Reason == "" {
					t.Errorf("placement(%+v) unexpectedly accepted", bad)
				}
			}
		})
	}

	// Default selection prefers the balanced MTP-3 profile (listed first) over the latency MTP-4 profile.
	t.Run("chipmatch_select_prefers_balanced_default", func(t *testing.T) {
		catalog, err := Catalog()
		if err != nil {
			t.Fatal(err)
		}
		var specs []chipmatch.Spec
		for _, m := range catalog.Models {
			if m.ModelID != "qwen/qwen3.8-27b" {
				continue
			}
			for _, s := range m.Specs {
				specs = append(specs, chipmatch.Spec{
					Name: s.Name,
					GPUs: chipmatch.Predicate{
						Vendor: s.GPUs.Vendor,
						CC:     s.GPUs.CC,
						Name:   s.GPUs.Name,
						ArchID: s.GPUs.ArchID,
					},
					Quantization: s.Weights.Quantization,
				})
			}
		}
		gpu := chipmatch.ReportedGPU(accelerator.NormalizeGPUName("MXN260"), accelerator.VendorMetaX, "", "")
		sel := chipmatch.Select(gpu, specs, nil)
		if !sel.Matched || sel.SpecIndex < 0 || sel.SpecIndex >= len(specs) {
			t.Fatalf("chipmatch.Select(MXN260) = %+v, want match for w8a8-vllm-metax-n260", sel)
		}
		if specs[sel.SpecIndex].Name != "w8a8-vllm-metax-n260" {
			t.Fatalf("chipmatch.Select(MXN260) = %+v (spec=%v), want w8a8-vllm-metax-n260", sel, specs[sel.SpecIndex].Name)
		}
	})
}
