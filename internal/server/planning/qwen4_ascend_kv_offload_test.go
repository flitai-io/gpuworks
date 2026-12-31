package planning

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/seed"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func loadQwen4SeedSpec(t *testing.T, specName string) (*inferencecatalog.InferenceModel, *inferencecatalog.InferenceSpec) {
	t.Helper()
	catalog, err := seed.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	for i := range catalog.Models {
		m := &catalog.Models[i]
		if m.ModelID != "qwen/qwen4-35b-a3b" {
			continue
		}
		for j := range m.Specs {
			if m.Specs[j].Name == specName {
				return m, &m.Specs[j]
			}
		}
	}
	t.Fatalf("missing qwen/qwen4-35b-a3b spec %q", specName)
	return nil, nil
}

func catalogSelectionFromSeedSpec(t *testing.T, model *inferencecatalog.InferenceModel, spec *inferencecatalog.InferenceSpec) deploy.CatalogSelection {
	t.Helper()
	resolver, err := json.Marshal(spec.Placement)
	if err != nil {
		t.Fatal(err)
	}
	hardware, err := json.Marshal(spec.GPUs)
	if err != nil {
		t.Fatal(err)
	}
	return deploy.CatalogSelection{
		ModelID:            model.ModelID,
		Engine:             spec.Engine,
		SpecName:           spec.Name,
		SpecSource:         model.Source,
		Image:              spec.Image,
		Placement:          resolver,
		GPUs:               hardware,
		Entrypoint:         spec.Entrypoint,
		ExtraArgs:          spec.Args,
		Env:                spec.Env,
		WeightBytes:        spec.WeightBytes,
		RuntimeWeightBytes: spec.RuntimeWeightBytes,
		ShmBytes:           spec.ShmBytes,
		MemlockUnlimited:   spec.MemlockUnlimited,
	}
}

func ascend910B4Node(t *testing.T, st *store.Store, name string, count int, memGiB int64) *store.Node {
	t.Helper()
	node, err := st.RegisterNode(name, store.HashToken("token-"+name), name)
	if err != nil {
		t.Fatal(err)
	}
	node.OS = "linux"
	node.Arch = "arm64"
	node.RuntimeDriver = "nerdctl"
	node.GPUVendor = "ascend"
	node.Kernel = "4.19.90-52.39.v2207.ky10.aarch64"
	node.DiskTotalKB = 2 << 30
	node.GPUs = make([]store.GPU, count)
	for i := 0; i < count; i++ {
		node.GPUs[i] = store.GPU{
			Index:       i,
			Name:        "Ascend 910B4",
			Vendor:      "ascend",
			MemoryTotal: memGiB << 30,
		}
	}
	return node
}

func hasMemlockUnlimited(dockerArgs []string) bool {
	for i := 0; i+1 < len(dockerArgs); i++ {
		if dockerArgs[i] == "--ulimit" && dockerArgs[i+1] == "memlock=-1:-1" {
			return true
		}
	}
	return false
}

// End-to-end contract test for the Qwen4-35B-A3B Ascend 910B4 1-card native
// Host DRAM KV-offload spec through image catalog seeding, deploy.Materialize,
// planning.PlanTemplateLaunch (including scheduler.Schedule), and placement
// accept/reject vectors.
func TestQwen4Ascend910B4KVOffloadEndToEndContract(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "qwen4_ascend_kv_offload"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := imagecatalog.SyncSeed(st.ImageCatalogRepo()); err != nil {
		t.Fatal(err)
	}

	const (
		r2Ref = "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:cann9.3-910b-vllm0.34.0rc1-r2"
		r3Ref = "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:cann9.3-910b-vllm0.34.0rc1-r3"
	)

	// r2 must stay untouched without a memory-tier KV offload declaration;
	// r3 carries the baked-in fix and declares memory_tier: supported.
	if got := ImageKVOffloadOf(st, r2Ref); got.MemoryTier != "" {
		t.Fatalf("ImageKVOffloadOf(r2) = %+v, want empty MemoryTier (r2 must remain untouched)", got)
	}
	if got := ImageKVOffloadOf(st, r3Ref); got.MemoryTier != "supported" {
		t.Fatalf("ImageKVOffloadOf(r3) = %+v, want MemoryTier=supported", got)
	}

	modelMeta, spec := loadQwen4SeedSpec(t, "w4a8-vllm-ascend-910b-tp1-dflash2-32g-v034-kvoffload")
	if spec.Image != r3Ref {
		t.Fatalf("kvoffload spec.Image = %q, want %q", spec.Image, r3Ref)
	}
	if !spec.Placement.RequiresSpecName() {
		t.Fatal("kvoffload spec must set placement.require_spec_name: true")
	}
	if slices.Contains(spec.ImageSources, spec.Image) {
		t.Fatalf("kvoffload image_sources %v duplicates image %q", spec.ImageSources, spec.Image)
	}
	if slices.Contains(spec.Args, "--kv-offloading-backend") {
		t.Fatalf("kvoffload args %v should not carry redundant --kv-offloading-backend", spec.Args)
	}
	if len(spec.Entrypoint) != 0 {
		t.Fatalf("kvoffload spec.Entrypoint = %v, want empty (custom wrapper entrypoint sets CommandKnown=false and blocks Ascend image-gated KV offload)", spec.Entrypoint)
	}
	if !slices.Contains(spec.Args, "--chat-template") {
		t.Fatalf("kvoffload args %v must pass --chat-template when using default vllm entrypoint", spec.Args)
	}

	// Step 1: deploy.Materialize parses the spec's real args (including --kv-offloading-size 64).
	mat, err := deploy.Materialize(deploy.MaterializeInput{
		Engine:       spec.Engine,
		TemplateArgs: spec.Args,
	})
	if err != nil {
		t.Fatalf("deploy.Materialize: %v", err)
	}
	if mat.Quick.KVOffloadingSize != 64 {
		t.Fatalf("Materialize Quick.KVOffloadingSize = %v, want 64", mat.Quick.KVOffloadingSize)
	}

	selection := catalogSelectionFromSeedSpec(t, modelMeta, spec)
	model, err := st.UpsertModel(&store.Model{
		Source:      "modelscope",
		SourceID:    "Eco-Tech/Qwen4-35B-A3B-w4a8",
		Name:        "Qwen4-35B-A3B-w4a8",
		Arch:        "qwen4_moe",
		WeightBytes: spec.WeightBytes,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Step 2: PlanTemplateLaunch resolves ImageKV.MemoryTier == supported from
	// r3, runs scheduler.Schedule on 1x Ascend 910B4 32 GiB, and derives 80 GiB
	// SHM (16 GiB default headroom + 64 GiB KV tier) plus memlock=-1:-1.
	node1x32 := ascend910B4Node(t, st, "ascend-1x32", 1, 32)
	req := LaunchRequest{
		Engine:     spec.Engine,
		Model:      model,
		Node:       node1x32,
		Selection:  selection,
		Placement:  Placement{GPUIndexes: []int{0}, TP: 1},
		Topology:   DistTopology{NNodes: 1, Role: "leader"},
		ModelMount: deploy.DefaultModelMount,
		ServedName: "qwen4",
		APIPort:    31000,
		Quick:      mat.Quick,
		Source:     LaunchSourceFromRequest(spec.Image, deploy.ContainerOverrides{}, deploy.ResourceLayer{}),
	}
	plan, refusal, err := PlanTemplateLaunch(context.Background(), st, storeNetworks(st), node1x32, req, selection)
	if err != nil {
		t.Fatalf("PlanTemplateLaunch(1x32): %v", err)
	}
	if refusal != nil || !plan.Output.Result.OK || plan.Output.Result.Plan == nil {
		t.Fatalf("1x 910B4 32 GiB rejected: result=%+v refusal=%+v", plan.Output.Result, refusal)
	}
	if !slices.Equal(plan.Output.Result.Plan.GPUIndexes, []int{0}) {
		t.Fatalf("scheduled GPUs = %v, want [0]", plan.Output.Result.Plan.GPUIndexes)
	}
	const wantShm = int64(80) << 30
	if plan.Resolved.ShmBytes != wantShm {
		t.Fatalf("plan.Resolved.ShmBytes = %d, want %d (80 GiB)", plan.Resolved.ShmBytes, wantShm)
	}
	if !hasMemlockUnlimited(plan.Resolved.DockerArgs) {
		t.Fatalf("plan.Resolved.DockerArgs = %v, want --ulimit memlock=-1:-1", plan.Resolved.DockerArgs)
	}
	if !slices.Contains(plan.Resolved.Argv, "--kv-offloading-size") {
		t.Fatalf("plan.Resolved.Argv = %v, want --kv-offloading-size", plan.Resolved.Argv)
	}

	// Step 3: Placement reject vectors — 24 GiB card and 2x 32 GiB cards must be refused.
	for _, tc := range []struct {
		name  string
		count int
		mem   int64
		idxs  []int
	}{
		{name: "24g_card_rejected", count: 1, mem: 24, idxs: []int{0}},
		{name: "2_cards_rejected", count: 2, mem: 32, idxs: []int{0, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badNode := ascend910B4Node(t, st, tc.name, tc.count, tc.mem)
			badReq := req
			badReq.Node = badNode
			badReq.Placement = Placement{GPUIndexes: tc.idxs, TP: tc.count}
			badPlan, badRefusal, err := PlanTemplateLaunch(context.Background(), st, storeNetworks(st), badNode, badReq, selection)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if badRefusal == nil && badPlan.Output.Result.OK {
				t.Fatalf("expected placement rejection for %s, got %+v", tc.name, badPlan.Output.Result)
			}
		})
	}
}

// Contract test for the 4-card Ascend 910B4 specs (DP4+EP4 throughput and TP4+EP4 native 1M).
func TestQwen4Ascend910B4FourCardSpecsPlacementAndLaunch(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "qwen4_ascend_4card"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := imagecatalog.SyncSeed(st.ImageCatalogRepo()); err != nil {
		t.Fatal(err)
	}

	node4 := ascend910B4Node(t, st, "ascend-4x32", 4, 32)
	node2 := ascend910B4Node(t, st, "ascend-2x32", 2, 32)

	for _, tc := range []struct {
		specName  string
		wantTP    int
		wantShm   int64
		wantFlags []string
	}{
		{
			specName:  "w4a8-vllm-ascend-910b-dp4-ep4-dflash2-32g-v034-throughput",
			wantTP:    1,
			wantShm:   512 << 30, // dp_shared_memory:true triggers engramSharedMemoryDefaultBytes (512 GiB)
			wantFlags: []string{"--data-parallel-size", "4", "--enable-expert-parallel"},
		},
		{
			specName:  "w4a8-vllm-ascend-910b-tp4-ep4-dflash2-32g-v034-1m",
			wantTP:    4,
			wantShm:   32 << 30,
			wantFlags: []string{"--tensor-parallel-size", "4", "--max-model-len", "1048576", "--block-size", "768"},
		},
	} {
		t.Run(tc.specName, func(t *testing.T) {
			modelMeta, spec := loadQwen4SeedSpec(t, tc.specName)
			mat, err := deploy.Materialize(deploy.MaterializeInput{
				Engine:       spec.Engine,
				TemplateArgs: spec.Args,
			})
			if err != nil {
				t.Fatalf("deploy.Materialize: %v", err)
			}
			selection := catalogSelectionFromSeedSpec(t, modelMeta, spec)
			model, err := st.UpsertModel(&store.Model{
				Source:      "modelscope",
				SourceID:    "Eco-Tech/Qwen4-35B-A3B-w4a8",
				Name:        "Qwen4-35B-A3B-w4a8",
				Arch:        "qwen4_moe",
				WeightBytes: spec.WeightBytes,
			})
			if err != nil {
				t.Fatal(err)
			}

			for _, placementTC := range []struct {
				name      string
				placement Placement
			}{
				{name: "pinned", placement: Placement{GPUIndexes: []int{0, 1, 2, 3}, TP: tc.wantTP}},
				{name: "auto", placement: Placement{}},
			} {
				t.Run(placementTC.name, func(t *testing.T) {
					req := LaunchRequest{
						Engine:     spec.Engine,
						Model:      model,
						Node:       node4,
						Selection:  selection,
						Placement:  placementTC.placement,
						Topology:   DistTopology{NNodes: 1, Role: "leader"},
						ModelMount: deploy.DefaultModelMount,
						ServedName: "qwen4",
						APIPort:    31000,
						Quick:      mat.Quick,
						Source:     LaunchSourceFromRequest(spec.Image, deploy.ContainerOverrides{}, deploy.ResourceLayer{}),
					}
					plan, refusal, err := PlanTemplateLaunch(context.Background(), st, storeNetworks(st), node4, req, selection)
					if err != nil {
						t.Fatalf("PlanTemplateLaunch(4x32, %s): %v", placementTC.name, err)
					}
					if refusal != nil || !plan.Output.Result.OK || plan.Output.Result.Plan == nil {
						t.Fatalf("4x 910B4 32 GiB (%s) rejected: result=%+v refusal=%+v", placementTC.name, plan.Output.Result, refusal)
					}
					if len(plan.Output.Result.Plan.GPUIndexes) != 4 {
						t.Fatalf("scheduled GPUs (%s) = %v, want 4 cards", placementTC.name, plan.Output.Result.Plan.GPUIndexes)
					}
					if plan.Resolved.ShmBytes != tc.wantShm {
						t.Fatalf("ShmBytes (%s) = %d, want %d", placementTC.name, plan.Resolved.ShmBytes, tc.wantShm)
					}
					if !hasMemlockUnlimited(plan.Resolved.DockerArgs) {
						t.Fatalf("DockerArgs (%s) = %v, want --ulimit memlock=-1:-1", placementTC.name, plan.Resolved.DockerArgs)
					}
					for _, flag := range tc.wantFlags {
						if !slices.Contains(plan.Resolved.Argv, flag) {
							t.Fatalf("Argv (%s) = %v, missing %q", placementTC.name, plan.Resolved.Argv, flag)
						}
					}
				})
			}

			badReq := LaunchRequest{
				Engine:     spec.Engine,
				Model:      model,
				Node:       node2,
				Selection:  selection,
				Placement:  Placement{GPUIndexes: []int{0, 1}, TP: 2},
				Topology:   DistTopology{NNodes: 1, Role: "leader"},
				ModelMount: deploy.DefaultModelMount,
				ServedName: "qwen4",
				APIPort:    31000,
				Quick:      mat.Quick,
				Source:     LaunchSourceFromRequest(spec.Image, deploy.ContainerOverrides{}, deploy.ResourceLayer{}),
			}
			badPlan, badRefusal, err := PlanTemplateLaunch(context.Background(), st, storeNetworks(st), node2, badReq, selection)
			if err != nil {
				t.Fatalf("unexpected error on 2x32: %v", err)
			}
			if badRefusal == nil && badPlan.Output.Result.OK {
				t.Fatalf("expected 2x32 rejection for %s, got %+v", tc.specName, badPlan.Output.Result)
			}
		})
	}
}
