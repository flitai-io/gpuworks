package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/proxy"
	"gpuworks.ai/gpuworks/internal/server/proxy/storeplane"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/templateexport"
)

func TestTemplateProbeRoutesByDeploymentOrPinsAnOrdinaryReplica(t *testing.T) {
	f := newTemplateFixture(t)
	mustCreateRow(t, f.st.DB().Model(&f.instance).Updates(map[string]any{"api_port": 30000, "ports": "[30000]"}).Error)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	t.Cleanup(upstream.Close)
	px := proxy.New(storeplane.New(f.st), noServingNetworks{}, tunnelTo{addr: strings.TrimPrefix(upstream.URL, "http://")}, nil, 0)
	t.Cleanup(px.Close)
	probe := templateProbe(px)
	for _, uuid := range []string{"", f.instance.UUID, "missing"} {
		r := probe(t.Context(), f.deployment.ID, uuid, "/v1/chat/completions", map[string]any{"max_tokens": 1})
		if uuid == "missing" {
			if !r.NoReplica || r.InstanceUUID != "" {
				t.Fatalf("pinned probe was rerouted: %+v", r)
			}
		} else if r.HTTPStatus != http.StatusOK || r.InstanceUUID != f.instance.UUID || r.Message != "" {
			t.Fatalf("target %q: %+v", uuid, r)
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

func TestTemplateRanksRequireRealNodesAndAllReplicas(t *testing.T) {
	f := newTemplateFixture(t)
	dep := f.deployment
	dep.NNodes = 2
	dep.NodeIDs = "[789234]"
	_, err := templateRanks(f.st, &dep, nil)
	assertTemplateReason(t, err, templateexport.ReasonDistributed)
	dep.NodeIDs = "[]"
	dep.Replicas = 2
	_, err = templateRanks(f.st, &dep, nil)
	assertTemplateReason(t, err, templateexport.ReasonDistributed)
}

func TestTemplateModelUsesOnlyThePrimaryWeightsBoundToEachRank(t *testing.T) {
	f := newTemplateFixture(t)
	f.model.WeightBytes = 0
	// An auxiliary model mounted on the same rank has no bearing on the
	// primary weights. Its file may already have been removed.
	other := store.InstanceModelFile{InstanceID: f.instance.ID, ModelID: f.model.ID + 1, ModelFileID: 99999}
	mustCreateRow(t, f.st.DB().Create(&other).Error)
	var in templateexport.Input
	ranks := []templateRank{{instance: f.instance}, {instance: store.Instance{ID: f.instance.ID + 99}}}
	mustCreateRow(t, loadTemplateModel(f.st, &f.model, ranks, &in))
	if in.Model.WeightBytes != 2969854224 || !slices.Equal(in.Model.ResolvedRevisions, []string{templateCommit, f.model.Revision}) {
		t.Fatalf("mixed bound and unbound ranks: %+v", in.Model)
	}
	mustCreateRow(t, f.st.DB().Model(&other).Update("model_id", f.model.ID).Error)
	if err := loadTemplateModel(f.st, &f.model, ranks, &in); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing primary file: %v", err)
	}
}

func TestTemplatePackageRequiresPinnedStorage(t *testing.T) {
	exporter := catalogTemplates{}
	_, err := exporter.templatePackage(t.Context(), 1, inferencecatalog.InferenceModel{ModelID: "org/absent"}, nil)
	assertTemplateReason(t, err, templateexport.ReasonTemplateAssets)
}

func TestTemplateLaunchRejectsAStaleRankOrDifferentCardCount(t *testing.T) {
	f := newTemplateFixture(t)
	rank := templateRank{instance: f.instance, unit: planning.Unit{Ranks: make([]planning.UnitRank, 2)}}
	rank.instance.NNodes = 2
	dep := f.deployment
	dep.NNodes = 2
	dep.Placement = `{"tp":2,"pp":1}`
	node, err := f.st.NodeByID(rank.instance.NodeID)
	mustCreateRow(t, err)
	in := templateexport.Input{Engine: dep.Engine, Image: dep.Image, GPUCount: 1}
	check := func() {
		t.Helper()
		err := verifyTemplateLaunch(&dep, rank, node, &f.model, deploy.CatalogSelection{}, deploy.SiteResourceDefault{}, &in)
		assertTemplateReason(t, err, templateexport.ReasonLaunchChanged)
	}
	check()
	desired, err := rank.instance.DesiredState()
	mustCreateRow(t, err)
	desired.NNodes = 2
	raw, err := json.Marshal(desired)
	mustCreateRow(t, err)
	rank.instance.DesiredStateJSON = string(raw)
	in.MultiNode = &parallelism.MultiNodeShape{Nodes: 2, TP: 4, PP: 1}
	check()
	in.MultiNode.TP = 2
	in.GPUCount = 2
	check()
}
