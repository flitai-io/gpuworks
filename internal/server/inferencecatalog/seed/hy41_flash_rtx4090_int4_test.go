package seed

import (
	"encoding/json"
	"path"
	"slices"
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
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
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
			entry, spec := catalogSpec(t, model, prefix+p.name)
			const image = "lazymio/vllm-backport:v0.14.5-sm89@sha256:90a0eb2a7d21550b3fb2f03f8c7bba5006e798c749e6228a507d2636ed8d1d7e"
			if spec.Engine != "vllm" || spec.Scenario != p.scenario || spec.Image != "docker.io/"+image {
				t.Fatalf("unexpected engine, scenario or image: %s %s %s", spec.Engine, spec.Scenario, spec.Image)
			}
			if !slices.Equal(spec.ImageSources, []string{"docker.m.daocloud.io/" + image, "mirror.gcr.io/" + image}) {
				t.Errorf("expected mirrors of the pinned amd64 image, got %v", spec.ImageSources)
			}
			wantSources := []inferencecatalog.WeightSource{
				{Provider: "huggingface", RepoID: "tencent/Hy4.1-flash-INT4", Revision: "511b3709fccd1889fbc2f5abb8b957fbdbaf1872"},
				{Provider: "modelscope", RepoID: "Tencent-Hunyuan/Hy4.1-flash-INT4", Revision: "12e42c7617bb392c74dfbabe5178c8d9f8e4bd88"},
			}
			if spec.Weights.Quantization != "int4" || !slices.Equal(spec.Weights.Sources, wantSources) {
				t.Fatalf("unexpected weights: %+v", spec.Weights)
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
				{"GeForce RTX 4090 D", 4, 1, 47.4, false},
				{"NVIDIA GeForce RTX 4090 Laptop GPU", 4, 1, 47.4, false},
				{"RTX 4090 48GB", 4, 1, 47.4, true},
				{"RTX 6000 Ada Generation", 4, 1, 48, false},
			} {
				match := chipmatch.Evaluate(chipmatch.GPU{Vendor: accelerator.VendorNVIDIA, Name: tc.name, CC: 8.9}, pred)
				plan, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
					Vendor: "nvidia", Count: tc.cards, NNodes: tc.nodes, MinMemoryGiB: tc.gib,
				})
				if err != nil || (match.Matched && plan.Reason == "") != tc.allowed {
					t.Fatalf("placement %+v: match %v, reason %q, err %v", tc, match.Matched, plan.Reason, err)
				}
				if tc.allowed && plan.Variables[placement.VarTPSize] != int64(2) {
					t.Errorf("expected TP2, got %v", plan.Variables)
				}
			}
			for _, tc := range []struct {
				name   string
				memory int64
				accept bool
			}{
				{"driver-reported-47.4-GiB", 48537 << 20, true},
				{"minimum-45-GiB", 45 << 30, true},
				{"below-minimum", (45 << 30) - (1 << 20), false},
				{"48-GiB", 48 << 30, true},
			} {
				t.Run(tc.name, func(t *testing.T) { checkHy41RTX4090DefaultPlacement(t, entry, spec, tc.memory, tc.accept) })
			}
			for flag, value := range map[string]string{
				"--tensor-parallel-size":   "${TP_SIZE}",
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

// Leave the parallelism and card selection unset, as on a fresh deployment form.
func checkHy41RTX4090DefaultPlacement(t *testing.T, model inferencecatalog.InferenceModel, spec inferencecatalog.InferenceSpec, memory int64, accept bool) {
	t.Helper()
	st, err := store.Open(memdb.DSN(t, "hy41_default_placement"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 2 << 40}})
	if err != nil {
		t.Fatal(err)
	}
	node := &store.Node{UUID: "ada", GPUVendor: spec.GPUs.Vendor, PathUsage: string(paths)}
	for i := range 8 {
		node.GPUs = append(node.GPUs, store.GPU{
			Index: i, Name: "NVIDIA GeForce RTX 4090", Vendor: node.GPUVendor,
			ComputeCapability: "8.9", MemoryTotal: memory,
		})
	}
	meta, err := json.Marshal(model.ModelConfig)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := deploy.Materialize(deploy.MaterializeInput{Engine: spec.Engine, TemplateArgs: spec.Args})
	if err != nil {
		t.Fatal(err)
	}
	input := planning.Input{
		Model: &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
		Node:  node, Engine: spec.Engine, Quick: launch.Quick,
		KVBytesPerToken:   model.KVBytesPerToken[spec.Engine],
		PlacementResolver: spec.Placement.Resolver, RuntimeWeightBytes: spec.RuntimeWeightBytes,
	}
	out := input.Evaluate(st)
	if !accept {
		if out.Result.OK || out.Result.Plan != nil {
			t.Fatalf("below the 45 GiB floor a replica must be rejected, got %+v", out.Result)
		}
		return
	}
	if out.PlacementError != nil || !out.Result.OK || out.Result.Plan == nil || len(out.Result.Plan.GPUIndexes) != 4 {
		t.Fatalf("expected a four-card replica, got %+v, placement error: %v", out.Result, out.PlacementError)
	}
	if memory == 48537<<20 {
		warned := slices.ContainsFunc(out.Warnings, func(w messages.Warning) bool {
			return w.Code == messages.WarningPlanningKVBelowContext
		})
		long := launch.Quick.MaxModelLen == 1048576
		if warned != long || out.Breakdown.EstimatedKVTokens <= 0 {
			t.Fatalf("only the 1M profile should warn without blocking placement on 47.4 GiB: KV tokens=%d, context=%d, warnings=%v",
				out.Breakdown.EstimatedKVTokens, launch.Quick.MaxModelLen, out.Warnings)
		}
	}
	engine, err := deploy.SelectEngine(spec.Engine)
	if err != nil {
		t.Fatal(err)
	}
	cards := len(out.Result.Plan.GPUIndexes)
	tp := input.Parallel.Assigned(cards).TP
	vars := placement.RuntimeVariables(out.Placement, cards, tp, deploy.DefaultModelMount)
	cmd := builtinLaunchInput(engine, node.GPUVendor, spec,
		launchOption{runtimeDriver: proto.RuntimePreferenceDocker}, cards, tp, vars)
	resolved, err := deploy.ResolveLaunch(cmd)
	if err != nil {
		t.Fatalf("default placement: %v", err)
	}
	if !containsArgumentPair(resolved.Argv, "--tensor-parallel-size", "2") ||
		!containsArgumentPair(resolved.Argv, "--pipeline-parallel-size", "2") {
		t.Errorf("expected TP2 × PP2 without placement overrides, got %v", resolved.Argv)
	}
}
