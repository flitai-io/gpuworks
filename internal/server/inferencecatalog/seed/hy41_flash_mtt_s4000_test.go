package seed

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestHy41MTTS4000Profiles(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s4000.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	const (
		model     = "tencent/hy4.1-flash"
		wantImage = "quay.io/gpuworks/gpuworks-runner:musa5.2.0-s4000-vllm-omni0.31.0-r1@sha256:81d4a5d4e381afc2239e81c0f23527c822acdd9333f5faa7129981ac2d0386d1"
		wantSWR   = "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:musa5.2.0-s4000-vllm-omni0.31.0-r1@sha256:81d4a5d4e381afc2239e81c0f23527c822acdd9333f5faa7129981ac2d0386d1"
	)
	wantSources := []inferencecatalog.WeightSource{
		{Provider: "modelscope", RepoID: "Tencent-Hunyuan/Hy4.1-flash-INT4", Revision: "12e42c7617bb392c74dfbabe5178c8d9f8e4bd88"},
		{Provider: "huggingface", RepoID: "tencent/Hy4.1-flash-INT4", Revision: "511b3709fccd1889fbc2f5abb8b957fbdbaf1872"},
	}

	for _, tc := range []struct {
		name      string
		scenario  string
		cards     int
		maxLen    string
		shmCutoff string
		hasDFly   bool
	}{
		{"int4-vllm-mthreads-s4000-tp8-dfly21", "latency", 8, "65536", "12288", true},
		{"int4-vllm-mthreads-s4000-tp8-128k", "balanced", 8, "131072", "12288", false},
		{"int4-vllm-mthreads-s4000-tp4-dfly21", "latency", 4, "65536", "0", true},
		{"int4-vllm-mthreads-s4000-tp4-throughput", "throughput", 4, "65536", "0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, spec := catalogSpec(t, model, tc.name)
			if spec.Engine != "vllm" || spec.Scenario != tc.scenario {
				t.Fatalf("engine/scenario = %s/%s, want vllm/%s", spec.Engine, spec.Scenario, tc.scenario)
			}
			if spec.Image != wantImage || !slices.Equal(spec.ImageSources, []string{wantSWR}) {
				t.Fatalf("unexpected image %q / sources %v", spec.Image, spec.ImageSources)
			}
			if spec.Weights.Quantization != "int4" || !slices.Equal(spec.Weights.Sources, wantSources) {
				t.Fatalf("unexpected weights: %+v", spec.Weights)
			}
			if got := spec.Env["QWEN4_SHM_CUTOFF_ELEMS"]; got != tc.shmCutoff {
				t.Errorf("QWEN4_SHM_CUTOFF_ELEMS = %q, want %q", got, tc.shmCutoff)
			}
			if got := spec.Env["QWEN4_A1_MAX_ELEMS"]; got != "589824" {
				t.Errorf("QWEN4_A1_MAX_ELEMS = %q, want 589824", got)
			}
			if !containsArgumentPair(spec.Args, "--max-model-len", tc.maxLen) {
				t.Errorf("expected --max-model-len %s", tc.maxLen)
			}
			if !containsArgumentPair(spec.Args, "--tensor-parallel-size", "${TP_SIZE}") {
				t.Errorf("expected --tensor-parallel-size ${TP_SIZE}")
			}
			if !containsArgumentPair(spec.Args, "--engram-config", `{"cpu_offload":true}`) {
				t.Errorf("expected host-offloaded Engram config")
			}
			if !deploy.EngramTablesStatedInHostMemory(spec.Engine, spec.Args, nil) {
				t.Fatal("expected deploy.EngramTablesStatedInHostMemory to detect host-offloaded Engram")
			}

			specIdx := slices.Index(spec.Args, "--speculative-config")
			if tc.hasDFly {
				if specIdx < 0 || specIdx+1 >= len(spec.Args) {
					t.Fatalf("missing --speculative-config")
				}
				var sc struct {
					Method   string `json:"method"`
					Tokens   int    `json:"num_speculative_tokens"`
					Adaptive bool   `json:"enable_adaptive_verification"`
				}
				if err := json.Unmarshal([]byte(spec.Args[specIdx+1]), &sc); err != nil {
					t.Fatalf("parse --speculative-config: %v", err)
				}
				if sc.Method != "mtp" || sc.Tokens != 3 || sc.Adaptive {
					t.Fatalf("unexpected speculative config: %+v", sc)
				}
			} else if specIdx >= 0 {
				t.Errorf("unexpected --speculative-config on non-DFly profile")
			}

			pred := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, Name: spec.GPUs.Name, CC: spec.GPUs.CC}
			if !chipmatch.Evaluate(chipmatch.GPU{Vendor: accelerator.VendorMooreThreads, Name: "MTT S4000"}, pred).Matched {
				t.Fatal("MTT S4000 should match selector")
			}
			if chipmatch.Evaluate(chipmatch.GPU{Vendor: accelerator.VendorMooreThreads, Name: "MTT S3000"}, pred).Matched {
				t.Fatal("MTT S3000 must not match S4000 selector")
			}
			plan, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
				Vendor: "mthreads", Count: tc.cards, NNodes: 1, MinMemoryGiB: 48,
			})
			if err != nil || plan.Reason != "" || plan.Variables[placement.VarTPSize] != int64(tc.cards) {
				t.Fatalf("expected valid TP%d placement on %d x 48 GiB S4000, got plan=%+v err=%v", tc.cards, tc.cards, plan, err)
			}
			badCount := 4
			if tc.cards == 4 {
				badCount = 8
			}
			if bad, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
				Vendor: "mthreads", Count: badCount, NNodes: 1, MinMemoryGiB: 48,
			}); err != nil || bad.Reason == "" {
				t.Fatalf("expected rejection for wrong GPU count %d, got plan=%+v err=%v", badCount, bad, err)
			}

			meta, err := json.Marshal(m.ModelConfig)
			if err != nil {
				t.Fatal(err)
			}
			const cardBytes int64 = 49152 << 20
			node := &store.Node{UUID: "mtt-s4000-node", GPUVendor: "mthreads", OS: "linux", Arch: "amd64", RuntimeDriver: "docker"}
			cards := make([]deploy.CardFacts, tc.cards)
			for i := range cards {
				cards[i] = deploy.CardFacts{Name: "MTT S4000", MemoryTotalBytes: cardBytes}
				node.GPUs = append(node.GPUs, store.GPU{Index: i, Name: "MTT S4000", Vendor: "mthreads", MemoryTotal: cardBytes})
			}
			launch, err := deploy.Materialize(deploy.MaterializeInput{Engine: spec.Engine, TemplateArgs: spec.Args, Cards: cards})
			if err != nil {
				t.Fatal(err)
			}
			in := planning.Input{
				Model: &store.Model{Name: m.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
				Node:  node, Engine: spec.Engine, Quick: launch.Quick, PlacementResolver: spec.Placement.Resolver,
				RuntimeWeightBytes: spec.RuntimeWeightBytes,
				EngramInHostMemory: true,
			}
			if out := in.Evaluate(st); !out.Result.OK {
				t.Fatalf("planner refused %s on %d x MTT S4000: result=%+v breakdown=%+v", tc.name, tc.cards, out.Result, out.Breakdown)
			}
		})
	}
}
