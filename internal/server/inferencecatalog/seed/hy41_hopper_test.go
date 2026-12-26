package seed

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

// The GPU selector handles names. Both recipes place Engram according to
// the smallest visible memory among the four selected GPUs.
func TestHy41HopperEngramPlacement(t *testing.T) {
	var image string
	for _, s := range []struct {
		name, scenario, seq, step, mem string
		pct                            int64
	}{
		{"int4-vllm-nvidia-h20-h200-tp4-ep4", "throughput", "512", "32768", "0.92", 92},
		{"int4-vllm-nvidia-h20-h200-tp4-ep4-latency", "latency", "512", "32768", "0.92", 92},
	} {
		_, spec := catalogSpec(t, "tencent/hy4.1-flash", s.name)
		if image == "" {
			image = spec.Image
		}
		if !strings.Contains(spec.Image, "@sha256:") || spec.Image != image {
			t.Fatalf("expected the same pinned image for both recipes, got %s", spec.Image)
		}
		if spec.Env["VLLM_DISABLED_KERNELS"] != "CutlassW4A8LinearKernel" {
			t.Errorf("%s: missing Hopper INT4 linear kernel workaround", s.name)
		}
		sources := spec.Weights.Sources
		if len(sources) < 2 || sources[0].Provider != "modelscope" || sources[1].Provider != "huggingface" {
			t.Fatalf("%s: expected ModelScope followed by Hugging Face, got %+v", s.name, sources)
		}
		if sources[0].RepoID != "Tencent-Hunyuan/Hy4.1-flash-INT4" || sources[1].RepoID != "tencent/Hy4.1-flash-INT4" ||
			sources[0].Revision == "" || sources[1].Revision == "" {
			t.Errorf("%s: expected pinned INT4 checkpoints, got %+v", s.name, sources)
		}
		if spec.Scenario != s.scenario || spec.Engine != "vllm" {
			t.Fatalf("%s: engine %q, scenario %q", s.name, spec.Engine, spec.Scenario)
		}
		for _, tc := range []struct {
			card         string
			count, nodes int
			gib          float64
			want         bool
		}{
			{"H20", 4, 1, 94, true},
			{"NVIDIA H20", 4, 1, 96, true},
			{"NVIDIA H20", 4, 1, 93, false},
			{"NVIDIA H20-3e", 4, 1, 140, true},
			{"NVIDIA H20 3e", 4, 1, 140, true},
			{"NVIDIA H200", 4, 1, 140, true},
			{"H200 NVL", 4, 1, 141, true},
			{"H200", 4, 1, 93.9, false},
			{"H200", 4, 1, 94, true},
			{"nvidia h200 nvl", 4, 1, 139.9, true},
			{"H200", 4, 2, 140, false},
			{"H20-3e", 2, 1, 140, false},
			{"H200", 8, 1, 140, false},
			{"H2000", 4, 1, 140, false},
			{"H100", 4, 1, 140, false},
			{"H20X", 4, 1, 141, false},
		} {
			match := chipmatch.Evaluate(chipmatch.GPU{Vendor: accelerator.VendorNVIDIA, Name: tc.card}, chipmatch.Predicate{Vendor: spec.GPUs.Vendor, Name: spec.GPUs.Name})
			plan, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
				Vendor: "nvidia", Names: slices.Repeat([]string{tc.card}, tc.count), Count: tc.count, NNodes: tc.nodes, MinMemoryGiB: tc.gib,
			})
			if err != nil {
				t.Fatal(err)
			}
			ok := match.Matched && plan.Reason == ""
			if ok != tc.want {
				t.Errorf("%s %+v: match %v, placement %q", s.name, tc, match.Matched, plan.Reason)
			}
			if !ok {
				continue
			}
			if plan.Variables["TP_SIZE"] != int64(4) {
				t.Fatalf("%s: TP size %v", s.name, plan.Variables["TP_SIZE"])
			}
			args, err := placement.Expand(spec.Args, placement.RuntimeVariables(plan, 4, 4, "/model"), false)
			if err != nil {
				t.Fatal(err)
			}
			engram := `{"cpu_offload":false}`
			wantMiB := 140 * 1024 * s.pct / 100
			if tc.gib < 140 {
				engram = `{"cpu_offload":true}`
				wantMiB = 94 * 1024 * s.pct / 100
			}
			if plan.GPUMemoryMiBPerDevice != wantMiB {
				t.Errorf("%s %+v: reserved %d MiB, want %d", s.name, tc, plan.GPUMemoryMiBPerDevice, wantMiB)
			}
			for flag, want := range map[string]string{
				"--attention-backend": "FLASHMLA_SPARSE", "--moe-backend": "humming", "--api-server-count": "8",
				"--engram-config": engram, "--max-num-seqs": s.seq, "--max-num-batched-tokens": s.step,
				"--gpu-memory-utilization": s.mem, "--max-model-len": "1048576",
			} {
				if !containsArgumentPair(args, flag, want) {
					t.Errorf("%s %+v: missing %s %s", s.name, tc, flag, want)
				}
			}
			if slices.Contains(args, "--profiler-config") {
				t.Errorf("%s: profiling should remain opt-in", s.name)
			}
			for _, flag := range []string{"--enable-expert-parallel", "--enable-prefix-caching", "--enable-chunked-prefill"} {
				if !slices.Contains(args, flag) {
					t.Errorf("%s: missing %s", s.name, flag)
				}
			}
			if s.scenario == "throughput" {
				for _, flag := range []string{"--speculative-config", "--long-prefill-token-threshold", "--long-prefill-token-threshold-adaptive", "--max-num-active-seqs", "--prefill-schedule-interval", "--async-scheduling-depth"} {
					if slices.Contains(args, flag) {
						t.Errorf("short-prompt recipe must not set %s", flag)
					}
				}
			}
			if s.scenario == "latency" && !containsArgumentPair(args, "--long-prefill-token-threshold", "4608") {
				t.Errorf("%s: missing --long-prefill-token-threshold 4608", s.name)
			}
			if s.scenario == "latency" && !containsArgumentPair(args, "--prefill-schedule-interval", "512") {
				t.Errorf("%s: missing --prefill-schedule-interval 512", s.name)
			}
			if s.scenario == "latency" && !containsArgumentPair(args, "--async-scheduling-depth", "4") {
				t.Errorf("%s: missing --async-scheduling-depth 4", s.name)
			}
			if s.scenario == "latency" && !slices.Contains(args, "--long-prefill-token-threshold-adaptive") {
				t.Error("missing adaptive long prefill limit")
			}
			if s.scenario == "latency" {
				i := slices.Index(args, "--speculative-config")
				if i < 0 || i+1 >= len(args) {
					t.Fatal("missing DFly configuration")
				}
				var draft struct {
					Method   string   `json:"method"`
					Count    int      `json:"num_speculative_tokens"`
					Schedule [][3]int `json:"num_speculative_tokens_per_batch_size"`
				}
				if err := json.Unmarshal([]byte(args[i+1]), &draft); err != nil {
					t.Fatalf("invalid DFly configuration: %v", err)
				}
				want := [][3]int{{1, 64, 3}, {65, 512, 0}}
				if draft.Method != "dfly" || draft.Count != 3 || !slices.Equal(draft.Schedule, want) {
					t.Errorf("incorrect DFly parameters on %s: %s", tc.card, args[i+1])
				}
			}
		}
	}
}
