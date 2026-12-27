package seed

import (
	"encoding/json"
	"path"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestHy41RTX4090INT4Profiles(t *testing.T) {
	const model = "tencent/hy4.1-flash"
	const prefix = "int4-vllm-rtx4090-48g-tp2-pp2-"
	for _, p := range []struct {
		name, scenario, context, seqs, batch, mem string
		drafts                                    int
	}{
		{"throughput", "throughput", "262144", "16", "576", "0.92", 3},
		{"1m", "latency", "1048576", "1", "5632", "0.90", 5},
	} {
		t.Run(p.name, func(t *testing.T) {
			_, spec := catalogSpec(t, model, prefix+p.name)
			if spec.Engine != "vllm" || spec.Scenario != p.scenario || !strings.Contains(spec.Image, "v0.14.5-sm89@sha256:") {
				t.Fatalf("unexpected engine, scenario or image: %s %s %s", spec.Engine, spec.Scenario, spec.Image)
			}
			if spec.Weights.Quantization != "int4" || len(spec.Weights.Sources) != 1 {
				t.Fatalf("unexpected weights: %+v", spec.Weights)
			}
			source := spec.Weights.Sources[0]
			if source.RepoID != "tencent/Hy4.1-flash-INT4" || len(source.Revision) != 40 || source.Subfolder != "" {
				t.Errorf("expected the full, pinned INT4 checkpoint, got %+v", source)
			}

			// One replica is TP2 × PP2. The client requests two replicas for an eight-GPU host.
			pred := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, Name: spec.GPUs.Name, CC: spec.GPUs.CC}
			for _, tc := range []struct {
				name         string
				cards, nodes int
				gib          float64
				allowed      bool
			}{
				{"NVIDIA GeForce RTX 4090", 4, 1, 47.4, true},
				{"RTX 4090", 4, 1, 24, false},
				{"RTX 4090", 2, 1, 47.4, false},
				{"RTX 4090", 8, 1, 47.4, false},
				{"RTX 4090", 4, 2, 47.4, false},
				{"RTX 4090D", 4, 1, 47.4, false},
				{"RTX 6000 Ada Generation", 4, 1, 48, false},
			} {
				match := chipmatch.Evaluate(chipmatch.GPU{Vendor: accelerator.VendorNVIDIA, Name: tc.name, CC: 8.9}, pred)
				plan, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
					Vendor: "nvidia", Count: tc.cards, NNodes: tc.nodes, MinMemoryGiB: tc.gib,
				})
				if err != nil || (match.Matched && plan.Reason == "") != tc.allowed {
					t.Fatalf("placement %+v: match %v, reason %q, err %v", tc, match.Matched, plan.Reason, err)
				}
				if tc.allowed && plan.Variables["TP_SIZE"] != int64(2) {
					t.Errorf("expected TP2, got %v", plan.Variables)
				}
			}
			for flag, value := range map[string]string{
				"--pipeline-parallel-size": "2", "--max-model-len": p.context,
				"--max-num-seqs": p.seqs, "--max-num-batched-tokens": p.batch,
				"--gpu-memory-utilization": p.mem, "--kv-cache-dtype": "fp8_ds_mla",
			} {
				if !containsArgumentPair(spec.Args, flag, value) {
					t.Errorf("expected %s %s", flag, value)
				}
			}
			config := func(flag string, out any) {
				t.Helper()
				i := slices.Index(spec.Args, flag)
				if i < 0 || i+1 >= len(spec.Args) {
					t.Fatalf("missing %s", flag)
				}
				if err := json.Unmarshal([]byte(spec.Args[i+1]), out); err != nil {
					t.Fatalf("%s: %v", flag, err)
				}
			}
			var engram struct {
				Offload bool `json:"cpu_offload"`
			}
			var draft struct {
				Method string `json:"method"`
				Tokens int    `json:"num_speculative_tokens"`
			}
			config("--engram-config", &engram)
			config("--speculative-config", &draft)
			if !engram.Offload || draft.Method != "dfly" || draft.Tokens != p.drafts {
				t.Fatalf("wrong Engram or DFly configuration: %+v %+v", engram, draft)
			}
			for _, flag := range []string{"--enable-chunked-prefill", "--enable-prefix-caching"} {
				if !slices.Contains(spec.Args, flag) {
					t.Errorf("missing %s", flag)
				}
			}
			if p.name == "1m" {
				if len(spec.Assets) != 1 || !slices.Equal(spec.PreStartArgv, []string{"python3", path.Join(spec.Assets[0].UnpackTo, "apply_patch.py")}) {
					t.Fatalf("long context needs the Indexer asset and hook: %+v %q", spec.Assets, spec.PreStartArgv)
				}
				if spec.Env["VLLM_SPARSE_INDEXER_MAX_LOGITS_MB"] != "576" {
					t.Error("missing Indexer workspace bound")
				}
			} else if len(spec.Assets) != 0 || len(spec.PreStartArgv) != 0 || spec.PreStartScript != "" {
				t.Error("the short prompt profile should not patch vLLM")
			}
		})
	}
}
