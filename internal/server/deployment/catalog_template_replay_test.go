package deployment

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/templateexport"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func mustCreateRow(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func assertTemplateReason(t *testing.T, err error, reason string) {
	t.Helper()
	var product *messages.ProductError
	if !errors.As(err, &product) || product.Params()["reason"] != reason {
		t.Fatalf("error %v, want %s", err, reason)
	}
}

func TestTemplateReplayCanonicalizesLegacyPDMode(t *testing.T) {
	selection := deploy.CatalogSelection{PDMode: "vllm-nixl", WeightProvider: "huggingface", WeightRepoID: "org/model", Quantization: "bf16"}
	spec, err := templateSpecFromSnapshot(selection, "runner:old")
	if err != nil || spec.PDMode != "vllm-nixl-ucx" {
		t.Fatalf("replayed PD mode %q, err %v", spec.PDMode, err)
	}
}

func TestTemplateSnapshotKeepsImageAliasesOnlyForTheSameImage(t *testing.T) {
	selection := deploy.CatalogSelection{Image: "runner:old", ImageSources: []string{"mirror:old"}, WeightProvider: "huggingface", WeightRepoID: "org/model", Quantization: "bf16"}
	for _, image := range []string{"runner:old", "runner:new"} {
		spec, err := templateSpecFromSnapshot(selection, image)
		if err != nil {
			t.Fatal(err)
		}
		if (len(spec.ImageSources) > 0) != (image == "runner:old") {
			t.Fatalf("image %s sources %v", image, spec.ImageSources)
		}
	}
}

func TestTemplateLayoutRecoversParallelismFromOlderLaunches(t *testing.T) {
	dep := &store.Deployment{Engine: "vllm", NNodes: 2}
	launch := proto.InstanceDesiredState{ResolvedLaunch: proto.ResolvedLaunch{Argv: []string{"--tensor-parallel-size", "4", "--pipeline-parallel-size", "2"}}}
	raw, err := json.Marshal(launch)
	mustCreateRow(t, err)
	ranks := []templateRank{{instance: store.Instance{DesiredStateJSON: string(raw)}}}
	var in templateexport.Input
	mustCreateRow(t, templateLayout(dep, planning.Placement{}, ranks, &in))
	if in.MultiNode == nil || *in.MultiNode != (parallelism.MultiNodeShape{TP: 4, PP: 2, Nodes: 2, Replicas: 1}) {
		t.Fatalf("recovered %+v", in.MultiNode)
	}
	ranks[0].instance.DesiredStateJSON = "{}"
	assertTemplateReason(t, templateLayout(dep, planning.Placement{}, ranks, &in), templateexport.ReasonLaunchMissing)
	ranks[0].instance.DesiredStateJSON = "{"
	if err := templateLayout(dep, planning.Placement{}, ranks, &in); err == nil {
		t.Fatal("corrupt launch accepted")
	}
	ranks[0].instance.DesiredStateJSON = string(raw)
	dep.ExtraArgs = "--seed '"
	if err := templateLayout(dep, planning.Placement{}, ranks, &in); err == nil || !strings.Contains(err.Error(), "extra_args") {
		t.Fatalf("corrupt parallel settings: %v", err)
	}
}

func TestTemplateLayoutCannotFlattenAsymmetricPDUnits(t *testing.T) {
	pd := &planning.PDPlacement{Mode: "vllm-nixl", Roles: map[string]planning.PDRole{
		pdmode.RolePrefill: {TP: 2, Units: []planning.PDUnit{{NodeUUID: "first"}, {NodeUUID: "second", Followers: []planning.PDRank{{NodeUUID: "third"}}}}},
	}}
	err := templateLayout(&store.Deployment{}, planning.Placement{PD: pd}, nil, &templateexport.Input{})
	assertTemplateReason(t, err, templateexport.ReasonRoleShape)
}

func TestTemplateRankReplaysOnlyItsOwnNetworkAndGeneration(t *testing.T) {
	record := planning.ScheduleRecord{Network: &planning.ScheduleNetwork{Compute: &planning.ComputeNetworkRecord{IP: "192.0.2.1", Name: "rdma", HCAs: []string{"mlx5_1"}}}}
	rank := templateRank{unit: planning.Unit{Ranks: make([]planning.UnitRank, 2)},
		instance: store.Instance{NNodes: 2, DistGroup: "current", DistAttempt: 1, ScheduleExpl: record.Encode()},
		leader:   store.Instance{ScheduleExpl: record.Encode()}}
	desired := &proto.InstanceDesiredState{NNodes: 2, DistGroup: "current", DistAttempt: 1}
	request := planning.LaunchRequest{Node: &store.Node{UUID: "a"}}
	mustCreateRow(t, rank.apply(&request, desired))
	if request.MasterAddr != "192.0.2.1" {
		t.Fatalf("missing leader address %q", request.MasterAddr)
	}
	desired.Peers = &proto.PeersFile{NNodes: 2, MasterAddr: "192.0.2.3", Ranks: []proto.PeerRank{
		{NodeUUID: "a", HCAs: []proto.PeerHCA{{Name: "mlx5_0"}}}, {NodeUUID: "b"},
	}}
	mustCreateRow(t, rank.apply(&request, desired))
	if !slices.Equal(request.Topology.Network.HCAs, []string{"mlx5_1"}) || request.MasterAddr != desired.Peers.MasterAddr {
		t.Fatal("lost launch network or rendezvous")
	}
	record.Network.Compute.HCAs = nil
	rank.instance.ScheduleExpl = record.Encode()
	mustCreateRow(t, rank.apply(&request, desired))
	if !slices.Equal(request.Topology.Network.HCAs, []string{"mlx5_0"}) {
		t.Fatal("older schedule lost its peer rails")
	}
	desired.Peers.Ranks[0].NodeUUID = "stale"
	assertTemplateReason(t, rank.apply(&request, desired), templateexport.ReasonLaunchChanged)
	desired.Peers = nil
	desired.DistAttempt++
	assertTemplateReason(t, rank.apply(&request, desired), templateexport.ReasonLaunchChanged)
	desired.DistAttempt--
	request.Placement.PD = &planning.PDPlacement{Mode: "vllm-nixl"}
	assertTemplateReason(t, rank.apply(&request, desired), templateexport.ReasonPD)
}

func TestTemplateReplayChecksFilePathsAndChecksums(t *testing.T) {
	asset := proto.RuntimeAsset{SHA256: "hash", File: "assets/entry.py", UnpackTo: "/opt/entry.py"}
	actual := proto.ResolvedLaunch{RuntimeAssets: []proto.RuntimeAsset{asset}}
	for _, field := range []string{"file", "target", "digest"} {
		other := asset
		switch field {
		case "file":
			other.File = "assets/other.py"
		case "target":
			other.UnpackTo = "/opt/other.py"
		case "digest":
			other.SHA256 = "new"
		}
		if sameExecutable(actual, proto.ResolvedLaunch{RuntimeAssets: []proto.RuntimeAsset{other}}) {
			t.Fatalf("ignored changed %s", field)
		}
	}
}

func TestTemplateModelUsesOnlyThePrimaryWeightsBoundToEachRank(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "template_primary_weights"), bus.New())
	mustCreateRow(t, err)
	t.Cleanup(func() { _ = st.Close() })
	model := store.Model{ID: 1, Revision: "main"}
	inst := store.Instance{ID: 1}
	file := store.ModelFile{ModelID: model.ID, Revision: "pinned", SizeBytes: 2969854224}
	mustCreateRow(t, st.DB().Create(&file).Error)
	mustCreateRow(t, st.DB().Create(&store.InstanceModelFile{InstanceID: inst.ID, ModelID: model.ID, ModelFileID: file.ID}).Error)
	// An auxiliary model mounted on the same rank has no bearing on the
	// primary weights. Its file may already have been removed.
	other := store.InstanceModelFile{InstanceID: inst.ID, ModelID: model.ID + 1, ModelFileID: 99999}
	mustCreateRow(t, st.DB().Create(&other).Error)
	var in templateexport.Input
	ranks := []templateRank{{instance: inst}, {instance: store.Instance{ID: inst.ID + 99}}}
	mustCreateRow(t, loadTemplateModel(st, &model, ranks, &in))
	if in.Model.WeightBytes != 2969854224 || !slices.Equal(in.Model.ResolvedRevisions, []string{file.Revision, model.Revision}) {
		t.Fatalf("mixed bound and unbound ranks: %+v", in.Model)
	}
	mustCreateRow(t, st.DB().Model(&other).Update("model_id", model.ID).Error)
	if err := loadTemplateModel(st, &model, ranks, &in); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing primary file: %v", err)
	}
}

func TestTemplateLaunchRejectsAStaleRankOrDifferentCardCount(t *testing.T) {
	dep := &store.Deployment{ID: 1, Engine: "vllm", Image: "runner:vllm", NNodes: 2, Placement: `{"tp":2,"pp":1}`}
	rank := templateRank{instance: store.Instance{UUID: "leader", NNodes: 2}, unit: planning.Unit{Ranks: make([]planning.UnitRank, 2)}}
	desired := proto.InstanceDesiredState{
		UUID: rank.instance.UUID, DeploymentID: dep.ID, Image: dep.Image, NNodes: 1,
		ResolvedLaunch: proto.ResolvedLaunch{Argv: []string{"--tensor-parallel-size", "2"}},
	}
	replay := templateReplay{dep: dep, image: dep.Image, model: &store.Model{}}
	allocation := templateAllocation{node: &store.Node{}, indexes: []int{0}}
	check := func() {
		t.Helper()
		assertTemplateReason(t, replay.verify(rank, allocation, &desired), templateexport.ReasonLaunchChanged)
	}
	check()
	desired.NNodes = 2
	replay.multiNode = &parallelism.MultiNodeShape{Nodes: 2, TP: 4, PP: 1}
	check()
	replay.multiNode.TP = 2
	allocation.indexes = []int{0, 1}
	check()
}

func TestServingLaunchKeepsOnlyExecutedSettings(t *testing.T) {
	in := templateexport.Input{
		TemplateEnv: map[string]string{"UNUSED": "spec"},
		UserEnv:     map[string]string{"UNUSED": "user", "PORT": "${API_PORT}"},
		TemplateSpec: &inferencecatalog.InferenceSpec{API: &inferenceapi.Contract{
			Metrics:    &inferenceapi.Metrics{Port: inferenceapi.MetricsPortSeparate},
			Operations: []inferenceapi.Operation{{Type: inferenceapi.OperationEmbeddings}},
		}},
	}
	launch := proto.ResolvedLaunch{
		Env:         map[string]string{"PORT": "31001"},
		APIContract: json.RawMessage(`{"operations":[{"type":"openai.chat"}]}`),
	}
	if err := captureServingLaunch(&in, launch, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(in.TemplateEnv) != 0 || len(in.UserEnv) != 1 || in.UserEnv["PORT"] != "${API_PORT}" {
		t.Fatalf("unexpected exported environment %+v %+v", in.TemplateEnv, in.UserEnv)
	}
	api := in.TemplateSpec.API
	if api == nil || api.Metrics == nil || api.Metrics.Port != inferenceapi.MetricsPortSeparate || len(api.Operations) != 1 || api.Operations[0].Type != inferenceapi.OperationChat {
		t.Fatalf("lost metrics or serving operation: %+v", api)
	}
	var empty templateexport.Input
	if err := captureServingLaunch(&empty, proto.ResolvedLaunch{}, nil, &store.Model{}, nil); err != nil || len(empty.Model.Operations) != 0 {
		t.Fatalf("inferred an undeclared API: %+v, %v", empty.Model.Operations, err)
	}
}

// A single-GPU vLLM-Omni 0.34 launch omits the global tensor-parallel flag and
// lets its stage configuration supply TP 1. Export replay must accept the
// omission while an ordinary single-card launch without the flag still fails
// as missing.
func TestTemplateReplayAcceptsSingleCardOmniOmittingDefaultTP(t *testing.T) {
	dep := &store.Deployment{ID: 1, Engine: "vllm", Image: "runner:omni", NNodes: 1, ExtraArgs: "--omni"}
	node := &store.Node{UUID: "node", GPUVendor: "nvidia", GPUs: []store.GPU{{Index: 0, Vendor: "nvidia", Name: "NVIDIA H20", MemoryTotal: 1 << 40}}}
	model := &store.Model{Name: "model"}
	capabilities := deploy.ImageCapabilities{EngineVersion: "0.34.0"}
	replay := templateReplay{dep: dep, model: model, image: dep.Image, imageCapabilities: capabilities}
	rank := templateRank{instance: store.Instance{UUID: "instance", NNodes: 1}}
	allocation := templateAllocation{node: node, indexes: []int{0}}

	request, _, _, err := planning.DeploymentLaunch(dep, nil, node, model, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Topology.NNodes = 1
	request.Source.Image = dep.Image
	request.ImageCapabilities = capabilities
	request.ImageKV = capabilities.KVOffload
	request.ModelMount = deploy.DefaultModelMount
	parallel := request.Placement.Parallelism(1).Assigned(1)
	plan, err := planning.ResolveAllocatedLaunch(request, allocation.indexes, len(allocation.indexes), parallel, 30000, nil, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deploy.LaunchParallelism(dep.Engine, plan.Resolved); err == nil {
		t.Fatalf("single-card Omni 0.34 launch should omit the global TP flag: %+v", plan.Resolved)
	}
	desired := proto.InstanceDesiredState{UUID: rank.instance.UUID, DeploymentID: dep.ID, Image: dep.Image, NNodes: 1, APIPort: 30000, ResolvedLaunch: plan.Resolved}
	desired.ModelMount = deploy.DefaultModelMount
	if err := replay.verify(rank, allocation, &desired); err != nil {
		t.Fatalf("Omni omission rejected: %v", err)
	}

	// The same launch without the version that omits TP is missing the flag.
	replay.imageCapabilities = deploy.ImageCapabilities{EngineVersion: "0.30.0"}
	assertTemplateReason(t, replay.verify(rank, allocation, &desired), templateexport.ReasonLaunchMissing)
}

func TestTemplateReplayUsesTheLaunchImagesKVDeclaration(t *testing.T) {
	dep := &store.Deployment{ID: 1, Engine: "vllm", Image: "registry.example/fixture:memory", NNodes: 1,
		Placement: `{"tp":1}`, QuickParams: `{"kv_offloading_size":8}`}
	rank := templateRank{instance: store.Instance{UUID: "leader", NNodes: 1}}
	allocation := templateAllocation{node: &store.Node{GPUs: []store.GPU{{Index: 0, Vendor: "ascend", MemoryTotal: 64 << 30}}}, indexes: []int{0}}
	model := &store.Model{Name: "fixture", WeightBytes: 1 << 30}
	req, _, _, err := planning.DeploymentLaunch(dep, nil, allocation.node, model, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Topology.NNodes = 1
	req.ImageKV = deploy.ImageKVOffload{Image: dep.Image, Engine: dep.Engine, Vendor: "ascend", MemoryTier: "supported"}
	plan, err := planning.ResolveAllocatedLaunch(req, allocation.indexes, 1, req.Placement.Parallelism(1), 30000, nil, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	desired := proto.InstanceDesiredState{UUID: rank.instance.UUID, DeploymentID: dep.ID, Image: dep.Image, APIPort: 30000, ResolvedLaunch: plan.Resolved}
	replay := templateReplay{dep: dep, image: dep.Image, model: model, imageCapabilities: deploy.ImageCapabilities{KVOffload: req.ImageKV}}
	if err := replay.verify(rank, allocation, &desired); err != nil {
		t.Fatal(err)
	}
	replay.imageCapabilities.KVOffload = deploy.ImageKVOffload{}
	assertTemplateReason(t, replay.verify(rank, allocation, &desired), templateexport.ReasonLaunchChanged)
}

func TestTemplateReplayHostRDMARailNetDevs(t *testing.T) {
	record := planning.ScheduleRecord{Network: &planning.ScheduleNetwork{Compute: &planning.ComputeNetworkRecord{
		Type: netplan.TypeHostRDMA, IP: "198.51.100.10", Name: "host-rdma", Interface: "ens1f0",
		HCAs: []string{"mlx5_0:1", "mlx5_1:1"},
	}}}
	rank := templateRank{
		unit:     planning.Unit{Ranks: make([]planning.UnitRank, 2)},
		instance: store.Instance{UUID: "leader", NNodes: 2, DistGroup: "g", DistAttempt: 1, ScheduleExpl: record.Encode()},
		leader:   store.Instance{ScheduleExpl: record.Encode()},
	}
	node := &store.Node{
		UUID: "node-a", Name: "node-a", GPUVendor: "kunlunxin",
		GPUs: []store.GPU{
			{Index: 0, Ident: "gpu-0", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotal: 96 << 30},
			{Index: 1, Ident: "gpu-1", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotal: 96 << 30},
		},
	}

	// 1. With desired.Peers: recovers RailNetDevs from peer HCAs in order; missing or "lo" clears it.
	for name, tc := range map[string]struct {
		hcas []proto.PeerHCA
		want []string
	}{
		"valid peer netdevs": {
			hcas: []proto.PeerHCA{{Name: "mlx5_0:1", NetDev: "ens1f0"}, {Name: "mlx5_1:1", NetDev: "ens1f1"}},
			want: []string{"ens1f0", "ens1f1"},
		},
		"missing peer netdev": {
			hcas: []proto.PeerHCA{{Name: "mlx5_0:1", NetDev: "ens1f0"}, {Name: "mlx5_1:1", NetDev: ""}},
			want: nil,
		},
		"loopback peer netdev": {
			hcas: []proto.PeerHCA{{Name: "mlx5_0:1", NetDev: "ens1f0"}, {Name: "mlx5_1:1", NetDev: "lo"}},
			want: nil,
		},
	} {
		t.Run("peers-"+name, func(t *testing.T) {
			req := planning.LaunchRequest{Node: node}
			desired := &proto.InstanceDesiredState{
				NNodes: 2, DistGroup: "g", DistAttempt: 1,
				ResolvedLaunch: proto.ResolvedLaunch{
					Peers: &proto.PeersFile{
						NNodes: 2, MasterAddr: "198.51.100.10",
						Ranks: []proto.PeerRank{{NodeUUID: "node-a", HCAs: tc.hcas}, {NodeUUID: "node-b"}},
					},
				},
			}
			mustCreateRow(t, rank.apply(&req, desired))
			if !slices.Equal(req.Topology.Network.RailNetDevs, tc.want) {
				t.Fatalf("RailNetDevs = %v, want %v", req.Topology.Network.RailNetDevs, tc.want)
			}
		})
	}

	// 2. Without desired.Peers: recovers RailNetDevs from EnvLayers.System[BKCL_RDMA_NICS]; missing or "lo" clears it.
	for name, tc := range map[string]struct {
		sysEnv map[string]string
		want   []string
	}{
		"valid system env":    {sysEnv: map[string]string{"BKCL_RDMA_NICS": "ens1f0,ens1f1"}, want: []string{"ens1f0", "ens1f1"}},
		"empty entry":         {sysEnv: map[string]string{"BKCL_RDMA_NICS": "ens1f0,"}, want: nil},
		"loopback system env": {sysEnv: map[string]string{"BKCL_RDMA_NICS": "ens1f0,lo"}, want: nil},
		"absent system env":   {sysEnv: nil, want: nil},
	} {
		t.Run("no-peers-"+name, func(t *testing.T) {
			req := planning.LaunchRequest{Node: node}
			desired := &proto.InstanceDesiredState{
				NNodes: 2, DistGroup: "g", DistAttempt: 1,
				ResolvedLaunch: proto.ResolvedLaunch{EnvLayers: proto.LaunchEnvLayers{System: tc.sysEnv}},
			}
			mustCreateRow(t, rank.apply(&req, desired))
			if !slices.Equal(req.Topology.Network.RailNetDevs, tc.want) {
				t.Fatalf("RailNetDevs = %v, want %v", req.Topology.Network.RailNetDevs, tc.want)
			}
		})
	}

	// 3. Full replay.verify succeeds without desired.Peers when system env carries BKCL_RDMA_NICS.
	model := &store.Model{Name: "fixture", WeightBytes: 1 << 30}
	allocation := templateAllocation{node: node, indexes: []int{0, 1}, idents: []string{"gpu-0", "gpu-1"}}
	t.Run("verify-without-peers", func(t *testing.T) {
		dep := &store.Deployment{ID: 1, Engine: "sglang", Image: "example/kunlun:sglang", NNodes: 2, Placement: `{"tp":4,"pp":1}`}
		req, _, _, err := planning.DeploymentLaunch(dep, nil, node, model, nil)
		mustCreateRow(t, err)
		req.Topology = planning.DistTopology{
			NNodes: 2, NodeRank: 0, Group: "g", Attempt: 1, NodeAddress: "198.51.100.10", NetworkName: "host-rdma",
			Network: deploy.ComputeNetwork{
				Type: netplan.TypeHostRDMA, Interface: "ens1f0",
				HCAs: []string{"mlx5_0:1", "mlx5_1:1"}, RailNetDevs: []string{"ens1f0", "ens1f1"},
			},
		}
		req.MasterAddr = "198.51.100.10"
		plan, err := planning.ResolveAllocatedLaunch(req, allocation.indexes, 2, req.Placement.Parallelism(2), 30000, nil, 0, false)
		mustCreateRow(t, err)
		desired := proto.InstanceDesiredState{
			UUID: rank.instance.UUID, DeploymentID: dep.ID, Image: dep.Image, Engine: dep.Engine,
			NNodes: 2, DistGroup: "g", DistAttempt: 1, APIPort: 30000,
			GPUIdents: allocation.idents, ResolvedLaunch: plan.Resolved,
		}
		replay := templateReplay{dep: dep, image: dep.Image, model: model}
		if err := replay.verify(rank, allocation, &desired); err != nil {
			t.Fatalf("replay without peers failed: %v", err)
		}
	})

	// 4. Legacy pre-PR Kunlun instance with manual BKCL_RDMA_NICS and no RailNetDevs
	// (neither Peers nor EnvLayers.System) still passes template replay.
	t.Run("verify-legacy-pre-pr-instance", func(t *testing.T) {
		dep := &store.Deployment{
			ID: 1, Engine: "sglang", Image: "example/kunlun:sglang", NNodes: 2,
			Placement: `{"tp":4,"pp":1}`, ContainerOverrides: `{"env":{"BKCL_RDMA_NICS":"rdma0"}}`,
		}
		req, _, _, err := planning.DeploymentLaunch(dep, nil, node, model, nil)
		mustCreateRow(t, err)
		req.Topology = planning.DistTopology{
			NNodes: 2, NodeRank: 0, Group: "g", Attempt: 1, NodeAddress: "198.51.100.10", NetworkName: "host-rdma",
			Network: deploy.ComputeNetwork{
				Type: netplan.TypeHostRDMA, Interface: "ens1f0",
				HCAs: []string{"mlx5_0:1", "mlx5_1:1"},
			},
		}
		req.MasterAddr = "198.51.100.10"
		plan, err := planning.ResolveAllocatedLaunch(req, allocation.indexes, 2, req.Placement.Parallelism(2), 30000, nil, 0, false)
		mustCreateRow(t, err)
		if plan.Resolved.Env["BKCL_RDMA_NICS"] != "rdma0" || plan.Resolved.EnvLayers.System["BKCL_RDMA_NICS"] != "" {
			t.Fatalf("legacy fixture env = %v system = %v", plan.Resolved.Env, plan.Resolved.EnvLayers.System)
		}
		desired := proto.InstanceDesiredState{
			UUID: rank.instance.UUID, DeploymentID: dep.ID, Image: dep.Image, Engine: dep.Engine,
			NNodes: 2, DistGroup: "g", DistAttempt: 1, APIPort: 30000,
			GPUIdents: allocation.idents, ResolvedLaunch: plan.Resolved,
		}
		replay := templateReplay{dep: dep, image: dep.Image, model: model}
		if err := replay.verify(rank, allocation, &desired); err != nil {
			t.Fatalf("legacy pre-PR replay failed: %v", err)
		}
	})
}
