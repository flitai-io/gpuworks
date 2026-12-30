package seed

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestDeepSeekV41Ascend910CSGLang2NodeDPLaunchAndAdmission(t *testing.T) {
	model, spec := catalogSpec(t, "deepseek-ai/deepseek-v4.1-flash-1214", "w4a8-sglang-ascend-910c-dp2-tp4-dspark")

	if spec.MultiNode != nil {
		t.Fatalf("multi_node = %+v, want nil so single-node 1x8 deploys by default while max_nodes=2 still allows 2x4", spec.MultiNode)
	}
	if spec.Placement.MaxNodes != 2 {
		t.Fatalf("placement.max_nodes = %d, want 2", spec.Placement.MaxNodes)
	}
	// pre_start_script runs under /bin/sh (dash on Ubuntu); sourcing bash-only
	// nnal/atb/set_env.sh fails with exit code 2 ("Syntax error: ( unexpected").
	if strings.Contains(spec.PreStartScript, "nnal/atb/set_env.sh") || strings.Contains(spec.PreStartScript, "nnal-sglang/atb/set_env.sh") {
		t.Fatalf("pre_start_script must not source bash-only nnal/atb/set_env.sh under /bin/sh")
	}

	makeGPU := func(nnodes, count, pp, tp int, memGiB float64) placement.GPU {
		names := make([]string, count)
		mems := make([]float64, count)
		idxs := make([]int, count)
		for i := 0; i < count; i++ {
			names[i] = "Ascend 910C"
			mems[i] = memGiB
			idxs[i] = i
		}
		return placement.GPU{
			Count: count, Vendor: "ascend", Names: names, MemoriesGiB: mems, MinMemoryGiB: memGiB, Indexes: idxs,
			NNodes: nnodes, PipelineParallel: pp, TensorParallel: tp, DataParallel: 1,
		}
	}

	// Reject unsupported topologies (1-node 4 dies, 2-node 8 dies, PP=2, TP=4, <60 GiB).
	for _, bad := range []struct {
		name string
		gpu  placement.GPU
	}{
		{"single-node 4 dies rejected", makeGPU(1, 4, 1, 8, 64)},
		{"two-node 8 dies rejected", makeGPU(2, 8, 1, 8, 64)},
		{"PP=2 rejected", makeGPU(1, 8, 2, 4, 64)},
		{"TP=4 rejected", makeGPU(1, 8, 1, 4, 64)},
		{"<60 GiB HBM rejected", makeGPU(1, 8, 1, 8, 56)},
	} {
		t.Run(bad.name, func(t *testing.T) {
			res, err := placement.Resolve(context.Background(), spec.Placement.Resolver, bad.gpu)
			if err != nil {
				t.Fatalf("placement.Resolve error: %v", err)
			}
			if res.Reason == "" {
				t.Fatalf("expected reject for %s, got accepted: %+v", bad.name, res)
			}
		})
	}

	// Accept both 1 node x 8 dies (primary single-host layout) and 2 nodes x 4 dies.
	res1x8, err := placement.Resolve(context.Background(), spec.Placement.Resolver, makeGPU(1, 8, 1, 8, 64))
	if err != nil || res1x8.Reason != "" {
		t.Fatalf("1x8 resolve = %+v, err=%v", res1x8, err)
	}
	if res1x8.GPUMemoryMiBPerDevice != 50176 {
		t.Fatalf("1x8 gpu_memory_mib_per_device = %d, want 50176", res1x8.GPUMemoryMiBPerDevice)
	}

	res, err := placement.Resolve(context.Background(), spec.Placement.Resolver, makeGPU(2, 4, 1, 8, 64))
	if err != nil || res.Reason != "" {
		t.Fatalf("2x4 resolve = %+v, err=%v", res, err)
	}
	if res.GPUMemoryMiBPerDevice != 50176 {
		t.Fatalf("gpu_memory_mib_per_device = %d, want 50176", res.GPUMemoryMiBPerDevice)
	}

	eng, err := deploy.SelectEngine(spec.Engine)
	if err != nil {
		t.Fatalf("SelectEngine(%q): %v", spec.Engine, err)
	}
	cards := make([]deploy.CardFacts, 4)
	for i := range cards {
		cards[i] = deploy.CardFacts{Name: "Ascend 910C", MemoryTotalBytes: 64 << 30}
	}
	mat, err := deploy.Materialize(deploy.MaterializeInput{Engine: spec.Engine, TemplateArgs: spec.Args, Cards: cards})
	if err != nil {
		t.Fatalf("Materialize: %v", err)
	}

	// Single-node 1x8 primary launch (no multi-node flags).
	launch1x8, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
		Engine:                  eng,
		Image:                   spec.Image,
		PreStartScript:          spec.PreStartScript,
		TemplateStartTimeoutSec: spec.StartTimeoutSec,
		PlacementVariables:      res1x8.Variables,
		Params: deploy.Params{
			ModelPath:        "/model",
			ServedName:       "deepseek-v4.1-flash-1214",
			Vendor:           "ascend",
			Host:             "127.0.0.1",
			APIPort:          30000,
			AssignedGPUs:     8,
			TensorParallel:   8,
			PipelineParallel: 1,
			DataParallel:     1,
			NNodes:           1,
			Quick:            mat.Quick,
			TemplateArgs:     mat.TemplateResidual,
			TemplateEnv:      spec.Env,
		},
	})
	if err != nil {
		t.Fatalf("1x8 ResolveLaunch: %v", err)
	}
	args1x8 := launch1x8.Entrypoint
	assertSGLangFlagValue(t, 0, args1x8, "--tp-size", "8")
	assertSGLangFlagValue(t, 0, args1x8, "--ep-size", "8")
	assertSGLangFlagValue(t, 0, args1x8, "--attn-dp-size", "2")
	assertSGLangFlagValue(t, 0, args1x8, "--mem-fraction-static", "0.83")
	assertSGLangFlagValue(t, 0, args1x8, "--reasoning-parser", "auto")
	assertSGLangFlagValue(t, 0, args1x8, "--tool-call-parser", "auto")
	assertSGLangFlagValue(t, 0, args1x8, "--port", "30000")
	if !slices.Contains(args1x8, "--enable-shared-experts-attn-tp") {
		t.Errorf("1x8 missing --enable-shared-experts-attn-tp: %v", args1x8)
	}
	for _, forbidden := range []string{"--nnodes", "--node-rank", "--dist-init-addr", "--shared-experts-tp-size", "--enable-dp-attention", "--dp-size"} {
		if slices.Contains(args1x8, forbidden) {
			t.Errorf("1x8 must not pass %s: %v", forbidden, args1x8)
		}
	}

	// Two-node 2x4 distributed launch (RFC 5737 documentation IPs).
	for rank := 0; rank < 2; rank++ {
		nodeAddr := "192.0.2.10"
		apiPort := 30000
		if rank == 1 {
			nodeAddr = "192.0.2.11"
			apiPort = 0
		}
		launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
			Engine:                  eng,
			Image:                   spec.Image,
			PreStartScript:          spec.PreStartScript,
			TemplateStartTimeoutSec: spec.StartTimeoutSec,
			PlacementVariables:      res.Variables,
			Params: deploy.Params{
				ModelPath:        "/model",
				ServedName:       "deepseek-v4.1-flash-1214",
				Vendor:           "ascend",
				Host:             "127.0.0.1",
				APIPort:          apiPort,
				AssignedGPUs:     4,
				TensorParallel:   8,
				PipelineParallel: 1,
				DataParallel:     1,
				NNodes:           2,
				NodeRank:         rank,
				Headless:         rank == 1,
				MasterAddr:       "192.0.2.10",
				MasterPort:       29500,
				NodeAddress:      nodeAddr,
				Quick:            mat.Quick,
				TemplateArgs:     mat.TemplateResidual,
				TemplateEnv:      spec.Env,
			},
		})
		if err != nil {
			t.Fatalf("rank %d ResolveLaunch: %v", rank, err)
		}
		// BuildSGLang places all flags in Entrypoint after "python -m sglang.launch_server".
		args := launch.Entrypoint
		assertSGLangFlagValue(t, rank, args, "--tp-size", "8")
		assertSGLangFlagValue(t, rank, args, "--ep-size", "8")
		assertSGLangFlagValue(t, rank, args, "--attn-dp-size", "2")
		if !slices.Contains(args, "--enable-shared-experts-attn-tp") {
			t.Errorf("rank %d missing --enable-shared-experts-attn-tp: %v", rank, args)
		}
		if slices.Contains(args, "--shared-experts-tp-size") {
			t.Errorf("rank %d must not pass --shared-experts-tp-size (rejected on non-Kimi models in SGLang 1.0.2): %v", rank, args)
		}
		assertSGLangFlagValue(t, rank, args, "--nnodes", "2")
		assertSGLangFlagValue(t, rank, args, "--dist-init-addr", "192.0.2.10:29500")
		assertSGLangFlagValue(t, rank, args, "--mem-fraction-static", "0.83")
		assertSGLangFlagValue(t, rank, args, "--reasoning-parser", "auto")
		assertSGLangFlagValue(t, rank, args, "--tool-call-parser", "auto")
		if slices.Contains(args, "--enable-dp-attention") {
			t.Errorf("rank %d must not pass removed SGLang 1.0 flag --enable-dp-attention: %v", rank, args)
		}
		if slices.Contains(args, "--dp-size") {
			t.Errorf("rank %d must not pass --dp-size alongside --tp-size 8 --attn-dp-size 2: %v", rank, args)
		}
		if rank == 0 {
			assertSGLangFlagValue(t, rank, args, "--node-rank", "0")
			assertSGLangFlagValue(t, rank, args, "--port", "30000")
		} else {
			assertSGLangFlagValue(t, rank, args, "--node-rank", "1")
			assertSGLangFlagValue(t, rank, args, "--port", "0")
		}
	}

	// Scheduler admission & KV pool estimate on 60 GiB and 64 GiB 910C dies.
	st, err := store.Open(filepath.Join(t.TempDir(), "910c-sglang.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	meta, err := json.Marshal(model.ModelConfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, hbmGiB := range []int64{60, 64} {
		node := &store.Node{UUID: "910c-sglang-node", GPUVendor: "ascend"}
		for i := 0; i < 4; i++ {
			node.GPUs = append(node.GPUs, store.GPU{
				Index:       i,
				Name:        "Ascend 910C",
				Vendor:      "ascend",
				MemoryTotal: hbmGiB << 30,
			})
		}
		gpu := scheduler.GPU{Index: 0, MemoryTotal: hbmGiB << 30}
		capBytes := gpu.CapacityFor(scheduler.Request{GPUMemUtil: 0.83})
		needBytes := res.GPUMemoryMiBPerDevice << 20
		if capBytes < needBytes {
			t.Fatalf("%d GiB 910C die capacity at 0.83 util = %d < need %d", hbmGiB, capBytes, needBytes)
		}
		// Evaluate both 1-node x 8-die and 2-node x 4-die shapes.
		node8 := &store.Node{UUID: "910c-sglang-node8", GPUVendor: "ascend"}
		for i := 0; i < 8; i++ {
			node8.GPUs = append(node8.GPUs, store.GPU{
				Index:       i,
				Name:        "Ascend 910C",
				Vendor:      "ascend",
				MemoryTotal: hbmGiB << 30,
			})
		}
		out1x8 := (planning.Input{
			Model:              &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
			Node:               node8,
			Engine:             spec.Engine,
			Quick:              mat.Quick,
			Parallel:           parallelism.Spec{TP: 8, PP: 1, DP: 1, NNodes: 1},
			ExpertParallel:     true,
			PlacementResolver:  spec.Placement.Resolver,
			RuntimeWeightBytes: spec.RuntimeWeightBytes,
			EngramInHostMemory: deploy.EngramTablesStatedInHostMemory(spec.Engine, spec.Args, nil),
		}).Evaluate(st)
		if !out1x8.Result.OK {
			t.Fatalf("%d GiB 1x8 910C SGLang evaluation refused: %+v", hbmGiB, out1x8.Result.Explain.Rejected)
		}
		out := (planning.Input{
			Model:              &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
			Node:               node,
			Engine:             spec.Engine,
			Quick:              mat.Quick,
			Parallel:           parallelism.Spec{TP: 8, PP: 1, DP: 1, NNodes: 2},
			ExpertParallel:     true,
			PlacementResolver:  spec.Placement.Resolver,
			RuntimeWeightBytes: spec.RuntimeWeightBytes,
			EngramInHostMemory: deploy.EngramTablesStatedInHostMemory(spec.Engine, spec.Args, nil),
		}).Evaluate(st)
		if !out.Result.OK {
			t.Fatalf("%d GiB 910C SGLang evaluation refused: %+v", hbmGiB, out.Result.Explain.Rejected)
		}
		if hbmGiB == 64 && out.Breakdown.KVPoolBytes < (2<<30) {
			t.Fatalf("64 GiB 910C SGLang KVPoolBytes = %d, want >= 2 GiB/die", out.Breakdown.KVPoolBytes)
		}
	}
}

func assertSGLangFlagValue(t *testing.T, rank int, argv []string, flag, want string) {
	t.Helper()
	for i := 0; i < len(argv)-1; i++ {
		if argv[i] == flag {
			if argv[i+1] != want {
				t.Errorf("rank %d %s = %q, want %q (argv=%v)", rank, flag, argv[i+1], want, argv)
			}
			return
		}
	}
	t.Errorf("rank %d missing %s %q (argv=%v)", rank, flag, want, argv)
}
