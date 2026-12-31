package seed

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestDeepSeekV41Ascend910C2NodeDPLaunchAndAdmission(t *testing.T) {
	model, spec := catalogSpec(t, "deepseek-ai/deepseek-v4.1-flash-1214", "w4a8-vllm-ascend-910c-dp2-tp4-dspark")

	if spec.MultiNode != nil {
		t.Fatalf("multi_node = %+v, want nil so single-node 1x8 deploys by default while max_nodes=2 still allows 2x4", spec.MultiNode)
	}
	if spec.Placement.MaxNodes != 2 {
		t.Fatalf("placement.max_nodes = %d, want 2", spec.Placement.MaxNodes)
	}
	if spec.ShmBytes != 256<<30 {
		t.Fatalf("shm_bytes = %d, want 256 GiB for 1x8 shared Engram tables", spec.ShmBytes)
	}
	if len(spec.Assets) != 1 || spec.Assets[0].File != "assets/dsv41-ascend-910b.tar.gz" || spec.Assets[0].UnpackTo != "/opt/gpuworks/dsv41-ascend-910b" {
		t.Fatalf("assets = %+v, want bundled 2 MiB SysV SHM THP hook asset", spec.Assets)
	}
	if !strings.Contains(spec.PreStartScript, "/opt/gpuworks/dsv41-ascend-910b") {
		t.Fatalf("pre_start_script must add /opt/gpuworks/dsv41-ascend-910b to PYTHONPATH")
	}
	for k, want := range map[string]string{
		"GPUWORKS_ASCEND_A2_ENGRAM_ROTATED_GATE":     "0",
		"GPUWORKS_ASCEND_A2_HYBRID_ALLTOALL_PREFILL": "0",
		"GPUWORKS_ASCEND_A2_SYSV_SHM":                "1",
	} {
		if got := spec.Env[k]; got != want {
			t.Fatalf("env[%q] = %q, want %q", k, got, want)
		}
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
			NNodes: nnodes, PipelineParallel: pp, TensorParallel: tp, DataParallel: 2,
		}
	}

	// Reject unsupported topologies (1-node 4 dies, 2-node 8 dies, PP=2, TP=2, <60 GiB).
	for _, bad := range []struct {
		name string
		gpu  placement.GPU
	}{
		{"single-node 4 dies rejected", makeGPU(1, 4, 1, 4, 64)},
		{"two-node 8 dies rejected", makeGPU(2, 8, 1, 4, 64)},
		{"PP=2 rejected", makeGPU(2, 4, 2, 2, 64)},
		{"TP=2 rejected", makeGPU(2, 4, 1, 2, 64)},
		{"<60 GiB HBM rejected", makeGPU(1, 8, 1, 4, 56)},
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
	res1x8, err := placement.Resolve(context.Background(), spec.Placement.Resolver, makeGPU(1, 8, 1, 4, 64))
	if err != nil || res1x8.Reason != "" {
		t.Fatalf("1x8 resolve = %+v, err=%v", res1x8, err)
	}
	if res1x8.GPUMemoryMiBPerDevice != 53248 {
		t.Fatalf("1x8 gpu_memory_mib_per_device = %d, want 53248", res1x8.GPUMemoryMiBPerDevice)
	}

	// Accept 2 nodes x 4 dies and verify rank-0 / rank-1 launch assembly.
	// vLLM 0.34.0 engine/arg_utils.py infers data_parallel_size_local=1,
	// data_parallel_rank=node_rank, data_parallel_master_ip=master_addr, and
	// internal DPLB mode from --nnodes 2 --node-rank 0|1 --master-addr ...
	// --master-port ... --data-parallel-size 2. Passing --data-parallel-start-rank
	// on non-headless rank 0 would autoswitch to external_lb and stop routing
	// requests to headless rank 1.
	res, err := placement.Resolve(context.Background(), spec.Placement.Resolver, makeGPU(2, 4, 1, 4, 64))
	if err != nil || res.Reason != "" {
		t.Fatalf("2x4 resolve = %+v, err=%v", res, err)
	}
	if res.GPUMemoryMiBPerDevice != 53248 {
		t.Fatalf("gpu_memory_mib_per_device = %d, want 53248", res.GPUMemoryMiBPerDevice)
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

	var runtimeAssets []proto.RuntimeAsset
	for _, a := range spec.Assets {
		runtimeAssets = append(runtimeAssets, proto.RuntimeAsset{
			File: a.File, SHA256: a.SHA256, SizeBytes: a.SizeBytes, UnpackTo: a.UnpackTo,
		})
	}

	// Verify single-host 1x8 launch assembly (no --nnodes, no --headless, DP=2 TP=4).
	launch1x8, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
		Engine:                   eng,
		Image:                    spec.Image,
		PreStartScript:           spec.PreStartScript,
		TemplateShmBytes:         spec.ShmBytes,
		TemplateMemlockUnlimited: spec.MemlockUnlimited,
		TemplateStartTimeoutSec:  spec.StartTimeoutSec,
		RuntimeAssets:            runtimeAssets,
		PlacementVariables:       res1x8.Variables,
		Params: deploy.Params{
			ModelPath:        "/model",
			ServedName:       "deepseek-v4.1-flash-1214",
			Vendor:           "ascend",
			Host:             "0.0.0.0",
			APIPort:          30000,
			AssignedGPUs:     8,
			TensorParallel:   4,
			PipelineParallel: 1,
			DataParallel:     2,
			NNodes:           1,
			Quick:            mat.Quick,
			TemplateArgs:     mat.TemplateResidual,
			TemplateEnv:      spec.Env,
		},
	})
	if err != nil {
		t.Fatalf("1x8 ResolveLaunch: %v", err)
	}
	assertSeedFlagValue(t, 0, launch1x8.Argv, "--data-parallel-size", "2")
	assertSeedFlagValue(t, 0, launch1x8.Argv, "--tensor-parallel-size", "4")
	assertSeedFlagValue(t, 0, launch1x8.Argv, "--port", "30000")
	if slices.Contains(launch1x8.Argv, "--nnodes") || slices.Contains(launch1x8.Argv, "--headless") {
		t.Errorf("1x8 single-node launch must omit --nnodes/--headless: %v", launch1x8.Argv)
	}
	if launch1x8.ShmBytes != 256<<30 {
		t.Errorf("1x8 launch.ShmBytes = %d, want 256 GiB", launch1x8.ShmBytes)
	}
	if !containsArgumentPair(launch1x8.DockerArgs, "--ulimit", "memlock=-1:-1") {
		t.Errorf("1x8 launch.DockerArgs = %v, want --ulimit memlock=-1:-1", launch1x8.DockerArgs)
	}
	if len(launch1x8.RuntimeAssets) != 1 || launch1x8.RuntimeAssets[0].File != "assets/dsv41-ascend-910b.tar.gz" {
		t.Errorf("1x8 launch.RuntimeAssets = %+v, want bundled SysV SHM THP asset", launch1x8.RuntimeAssets)
	}
	for k, want := range map[string]string{
		"GPUWORKS_ASCEND_A2_ENGRAM_ROTATED_GATE":     "0",
		"GPUWORKS_ASCEND_A2_HYBRID_ALLTOALL_PREFILL": "0",
		"GPUWORKS_ASCEND_A2_SYSV_SHM":                "1",
	} {
		if got := launch1x8.Env[k]; got != want {
			t.Errorf("1x8 launch.Env[%q] = %q, want %q", k, got, want)
		}
	}

	forbiddenExplicitDP := []string{
		"--data-parallel-rank",
		"--data-parallel-start-rank",
		"--data-parallel-size-local",
		"--data-parallel-external-lb",
		"--data-parallel-hybrid-lb",
	}
	for rank := 0; rank < 2; rank++ {
		nodeAddr := "192.0.2.10"
		if rank == 1 {
			nodeAddr = "192.0.2.11"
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
				Host:             "0.0.0.0",
				APIPort:          30000,
				AssignedGPUs:     4,
				TensorParallel:   4,
				PipelineParallel: 1,
				DataParallel:     2,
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
		for _, flag := range forbiddenExplicitDP {
			if slices.Contains(launch.Argv, flag) {
				t.Errorf("rank %d must omit %s so vLLM 0.34 keeps internal DPLB mode: %v", rank, flag, launch.Argv)
			}
		}
		assertSeedFlagValue(t, rank, launch.Argv, "--distributed-executor-backend", "mp")
		assertSeedFlagValue(t, rank, launch.Argv, "--nnodes", "2")
		assertSeedFlagValue(t, rank, launch.Argv, "--master-addr", "192.0.2.10")
		assertSeedFlagValue(t, rank, launch.Argv, "--master-port", "29500")
		assertSeedFlagValue(t, rank, launch.Argv, "--data-parallel-size", "2")
		assertSeedFlagValue(t, rank, launch.Argv, "--tensor-parallel-size", "4")
		if rank == 0 {
			assertSeedFlagValue(t, rank, launch.Argv, "--node-rank", "0")
			assertSeedFlagValue(t, rank, launch.Argv, "--port", "30000")
			if slices.Contains(launch.Argv, "--headless") {
				t.Errorf("rank 0 should not be headless: %v", launch.Argv)
			}
		} else {
			assertSeedFlagValue(t, rank, launch.Argv, "--node-rank", "1")
			if !slices.Contains(launch.Argv, "--headless") {
				t.Errorf("rank 1 must pass --headless: %v", launch.Argv)
			}
			if slices.Contains(launch.Argv, "--port") {
				t.Errorf("rank 1 should not bind --port: %v", launch.Argv)
			}
		}
	}

	// Scheduler admission & KV pool estimate on 60 GiB and 64 GiB 910C dies.
	st, err := store.Open(filepath.Join(t.TempDir(), "910c.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	meta, err := json.Marshal(model.ModelConfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, hbmGiB := range []int64{60, 64} {
		node := &store.Node{UUID: "910c-node", GPUVendor: "ascend"}
		for i := 0; i < 4; i++ {
			node.GPUs = append(node.GPUs, store.GPU{
				Index:       i,
				Name:        "Ascend 910C",
				Vendor:      "ascend",
				MemoryTotal: hbmGiB << 30,
			})
		}
		gpu := scheduler.GPU{Index: 0, MemoryTotal: hbmGiB << 30}
		capBytes := gpu.CapacityFor(scheduler.Request{GPUMemUtil: 0.90})
		needBytes := res.GPUMemoryMiBPerDevice << 20
		if capBytes < needBytes {
			t.Fatalf("%d GiB 910C die capacity at 0.90 util = %d < need %d", hbmGiB, capBytes, needBytes)
		}
		node8 := &store.Node{UUID: "910c-node8", GPUVendor: "ascend"}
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
			Parallel:           parallelism.Spec{TP: 4, PP: 1, DP: 2, NNodes: 1},
			ExpertParallel:     true,
			PlacementResolver:  spec.Placement.Resolver,
			RuntimeWeightBytes: spec.RuntimeWeightBytes,
			EngramInHostMemory: deploy.EngramTablesStatedInHostMemory(spec.Engine, spec.Args, nil),
		}).Evaluate(st)
		if !out1x8.Result.OK {
			t.Fatalf("%d GiB 1x8 910C evaluation refused: %+v", hbmGiB, out1x8.Result.Explain.Rejected)
		}
		if hbmGiB == 64 && out1x8.Breakdown.KVPoolBytes < (4<<30) {
			t.Fatalf("64 GiB 1x8 910C KVPoolBytes = %d, want >= 4 GiB/die", out1x8.Breakdown.KVPoolBytes)
		}
		out := (planning.Input{
			Model:              &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
			Node:               node,
			Engine:             spec.Engine,
			Quick:              mat.Quick,
			Parallel:           parallelism.Spec{TP: 4, PP: 1, DP: 2, NNodes: 2},
			ExpertParallel:     true,
			PlacementResolver:  spec.Placement.Resolver,
			RuntimeWeightBytes: spec.RuntimeWeightBytes,
			EngramInHostMemory: deploy.EngramTablesStatedInHostMemory(spec.Engine, spec.Args, nil),
		}).Evaluate(st)
		if !out.Result.OK {
			t.Fatalf("%d GiB 910C evaluation refused: %+v", hbmGiB, out.Result.Explain.Rejected)
		}
		if hbmGiB == 64 && out.Breakdown.KVPoolBytes < (4<<30) {
			t.Fatalf("64 GiB 910C KVPoolBytes = %d, want >= 4 GiB/die", out.Breakdown.KVPoolBytes)
		}
	}
}

func assertSeedFlagValue(t *testing.T, rank int, argv []string, flag, want string) {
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
