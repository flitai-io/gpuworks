package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func localRankRequest(t *testing.T) (*Service, dto.DeployRequest) {
	t.Helper()
	s, root, selection := localRankFixture(t)
	// Same single-node target and GPU facts as createFixture. There is one
	// rank, irrespective of how many nodes have a copy of the directory.
	if err := s.d.Store.UpdateNodeStatus("holder", proto.NodeStatus{
		Sys:  proto.SysInfo{Hostname: "holder", Arch: "amd64", GPUVendor: "nvidia", Framework: "cuda", FrameworkVersion: "12.4"},
		GPUs: []proto.GPUInfo{{Index: 0, Name: "NVIDIA H100", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0", MemoryTotalBytes: 80 << 30, Healthy: true}},
	}); err != nil {
		t.Fatal(err)
	}
	return s, dto.DeployRequest{Name: "ranked", ModelID: root.ID, TemplateID: selection.Model.ID, TemplateSpecName: selection.Spec.Name, NodeUUID: "holder"}
}

func checkNoRankWrites(t *testing.T, st *store.Store, copies int64) {
	t.Helper()
	for _, row := range []struct {
		model any
		count int64
	}{{&store.Model{}, 1}, {&store.ModelFile{}, copies}, {&store.LocalRankLink{}, 0}} {
		var n int64
		if err := st.DB().Model(row.model).Count(&n).Error; err != nil || n != row.count {
			t.Fatalf("after refusal %T rows = %d, want %d, err=%v", row.model, n, row.count, err)
		}
	}
	if deps, err := st.ListDeployments(); err != nil || len(deps) != 0 {
		t.Fatalf("after refusal deployments = %d, err=%v", len(deps), err)
	}
}

func TestLocalRankCreateRefusesAnUnreadableSecondCopy(t *testing.T) {
	s, req := localRankRequest(t)
	st := s.d.Store
	second, err := st.RegisterNode("second", store.HashToken("second"), "second")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegisterModelFile(store.FileRef{NodeID: second.ID, StorageID: st.DefaultLocalStorageID(), ModelID: req.ModelID}, "/models/pack", 15<<30); err != nil {
		t.Fatal(err)
	}
	// hub/session_wait.go returns a plain error for a disconnected node.
	// hub/rpc_remote_error.go decodes the unknown-method sentinel.
	offline := errors.New("node not connected: second")
	incomplete := localRankInspection()
	incomplete.RankDirectories = nil
	partial, err := json.Marshal(incomplete)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		reply json.RawMessage
		err   error
		code  string
		kind  Kind
	}{
		{"offline", nil, offline, messages.ErrorModelSourceUnavailable, KindConflict},
		{"old agent", nil, proto.ErrRPCUnknownMethod, messages.ErrorAgentUpgradeRequired, KindConflict},
		{"truncated response", json.RawMessage("{"), nil, messages.ErrorModelSourceUnavailable, KindConflict},
		{"incomplete directory", partial, nil, messages.ErrorLocalRankWeightsInvalid, KindInvalid},
		{"deadline", nil, context.DeadlineExceeded, "", KindInternal},
		{"canceled", nil, context.Canceled, "", KindInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			s.d.CallNode = func(_ context.Context, uuid, method string, _ any) (json.RawMessage, error) {
				if method != proto.RPCModelInspectDir {
					t.Fatalf("unexpected method %s", method)
				}
				calls = append(calls, uuid)
				if uuid == "second" {
					return tc.reply, tc.err
				}
				in := localRankInspection()
				in.RankDirectories = in.RankDirectories[:1]
				in.RankDirectories[0].SizeBytes = in.SizeBytes
				return json.Marshal(in)
			}
			created, err := s.Create(t.Context(), testCaller, req)
			if created != nil || err == nil || len(calls) != 2 || calls[0] != "holder" || calls[1] != "second" {
				t.Fatalf("calls=%v, created=%t, err=%v", calls, created != nil, err)
			}
			if KindOf(err) != tc.kind || (tc.err != nil && !errors.Is(err, tc.err)) {
				t.Errorf("refusal kind=%d cause=%v", KindOf(err), err)
			}
			if tc.code == "" && err != tc.err {
				t.Errorf("cancellation or deadline was wrapped: %v", err)
			}
			if tc.code != "" {
				msg := ProductMessage(err)
				if msg.Code != tc.code || msg.Params["node"] != "second" {
					t.Errorf("second source not identified: %+v", msg)
				}
			}
			checkNoRankWrites(t, st, 2)
		})
	}
}

func TestLocalRankReadFailureIsNotAFieldError(t *testing.T) {
	s, req := localRankRequest(t)
	st := s.d.Store
	failure := errors.New("source facts unavailable")
	const hook = "test:local_rank_read"
	var failedTable string
	if err := st.DB().Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if failedTable != "" && tx.Statement.Table == failedTable {
			tx.AddError(failure)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Callback().Query().Remove(hook) })
	for _, table := range []string{"model_files", "storage_nodes", "models"} {
		t.Run(table, func(t *testing.T) {
			failedTable = table
			resp, err := s.EvaluateAs(t.Context(), testCaller, dto.EvaluateRequest{DeployRequest: req})
			if !errors.Is(err, failure) || KindOf(err) != KindInternal || len(resp.Errors) != 0 {
				t.Errorf("evaluation kind=%d, err=%v, fields=%+v", KindOf(err), err, resp.Errors)
			}
			created, err := s.Create(t.Context(), testCaller, req)
			if created != nil || !errors.Is(err, failure) || KindOf(err) != KindInternal {
				t.Errorf("creation kind=%d, err=%v", KindOf(err), err)
			}
			failedTable = ""
			checkNoRankWrites(t, st, 1)
		})
	}
}

func TestLocalRankLocationMustBeReadable(t *testing.T) {
	for _, name := range []string{"deletion reserved", "storage no longer applies", "missing node"} {
		t.Run(name, func(t *testing.T) {
			s, req := localRankRequest(t)
			st := s.d.Store
			files, err := st.ModelFilesForModel(req.ModelID)
			if err != nil || len(files) != 1 {
				t.Fatalf("source files: %v", err)
			}
			f := files[0]
			switch name {
			case "deletion reserved":
				release, err := st.ReserveModelFileDeletion(store.FileRef{NodeID: f.NodeID, StorageID: f.StorageID, ModelID: f.ModelID})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(release)
			case "storage no longer applies":
				if err := st.DB().Model(&store.Storage{}).Where("id = ?", f.StorageID).Update("all_nodes", false).Error; err != nil {
					t.Fatal(err)
				}
			case "missing node":
				if err := st.DB().Model(&f).Update("node_id", f.NodeID+1).Error; err != nil {
					t.Fatal(err)
				}
			}
			s.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
				t.Fatal("sent a directory inspection for an unavailable location")
				return nil, nil
			}
			if _, err = s.EvaluateAs(t.Context(), testCaller, dto.EvaluateRequest{DeployRequest: req}); KindOf(err) != KindConflict || !containsProductCode(err, messages.ErrorModelSourceUnavailable) {
				t.Fatalf("preview location refusal kind=%d err=%v", KindOf(err), err)
			}
			if _, err = s.Create(t.Context(), testCaller, req); KindOf(err) != KindConflict || !containsProductCode(err, messages.ErrorModelSourceUnavailable) {
				t.Fatalf("location refusal kind=%d err=%v", KindOf(err), err)
			}
			checkNoRankWrites(t, st, 1)
		})
	}
}

func TestLocalRankInspectionReadsOnlySourceNodes(t *testing.T) {
	s, root, sel := localRankFixture(t)
	st := s.d.Store
	unrelated := make([]store.Node, 200)
	for i := range unrelated {
		unrelated[i].UUID = fmt.Sprintf("other-%d", i)
	}
	if err := st.DB().CreateInBatches(&unrelated, 25).Error; err != nil {
		t.Fatal(err)
	}
	const hook = "test:local_rank_nodes"
	var nodeRows int64
	if err := st.DB().Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "nodes" {
			nodeRows += tx.RowsAffected
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Callback().Query().Remove(hook) })
	s.d.CallNode = func(_ context.Context, uuid, method string, _ any) (json.RawMessage, error) {
		if uuid != "holder" || method != proto.RPCModelInspectDir {
			t.Fatalf("unexpected RPC %s %s", uuid, method)
		}
		return json.Marshal(localRankInspection())
	}
	c := &createState{s: s, ctx: t.Context(), selection: sel}
	if _, err := s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &c.selection, sel.Model.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.inspectLocalRanks(); err != nil {
		t.Fatal(err)
	}
	if nodeRows != 1 {
		t.Errorf("read %d node rows for one source", nodeRows)
	}
}

func TestLocalRankLaunchUsesMeasuredDiskAndRuntimeWeights(t *testing.T) {
	s, root, sel := localRankFixture(t)
	st := s.d.Store
	model, err := s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &sel, sel.Model.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
		in := localRankInspection()
		in.RankDirectories[0].SizeBytes, in.RankDirectories[1].SizeBytes = 4<<30, 7<<30
		return json.Marshal(in)
	}
	c := &createState{s: s, ctx: t.Context(), model: model, selection: sel, req: &dto.DeployRequest{Image: sel.Spec.Image}}
	if err := c.inspectLocalRanks(); err != nil {
		t.Fatal(err)
	}
	target, err := st.RegisterNode("receiver", store.HashToken("receiver"), "receiver")
	if err != nil {
		t.Fatal(err)
	}
	target.GPUs = []store.GPU{{Index: 0, MemoryTotal: 80 << 30, Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0"}}
	// The first 4-GiB artifact would fit in 6 GiB. The target needs the
	// second one (7 GiB), including that directory's companion files.
	target.PathUsage = `[{"kind":"models","path":"/opt/gpuworks/models","available_bytes":6442450944,"total_bytes":8589934592}]`
	launch := func(snapshot deploy.CatalogSelection, runtime, total int64) map[string]any {
		t.Helper()
		snapshot.RuntimeWeightBytes = runtime
		plan, err := planning.PlanLaunch(t.Context(), st, s.networks(), planning.LaunchRequest{
			Engine: "vllm", Model: c.model, Node: target, Selection: snapshot, Placement: planning.Placement{TP: 3},
			Topology: planning.DistTopology{NNodes: 3, NodeRank: 1, Headless: true},
			Source:   planning.LaunchSource{Image: sel.Spec.Image}, Quick: deploy.LaunchConfig{GPUMemUtil: 0.9},
		})
		if err != nil {
			t.Fatal(err)
		}
		out := plan.Output
		if out.Breakdown.WeightBytes != total || out.Result.OK || out.Result.Message.Code != scheduler.ReasonInsufficientDisk {
			t.Fatalf("runtime=%d, estimated total=%d, refusal=%+v", runtime, out.Breakdown.WeightBytes, out.Result.Message)
		}
		params := out.Result.Message.Params
		if params["required_bytes"] != int64(7<<30) || params["storage_id"] != st.DefaultLocalStorageID() {
			t.Fatalf("wrong disk requirement: %+v", params)
		}
		if len(out.Result.Explain.Filters) == 0 || !reflect.DeepEqual(out.Result.Explain.Filters[0], out.Result.Message) {
			t.Fatalf("filter lost disk details: %+v", out.Result.Explain)
		}
		return params
	}
	pending := launch(snapshotTemplateSelection(c.selection, sel.Spec.Image), 0, 3*7<<30)
	if pending["path"] != nil || pending["model_id"] != nil {
		t.Errorf("a pending registration has no allocated path or model ID: %+v", pending)
	}
	dep, err := st.InTenant(store.DefaultTenantID).CreateDeploymentFromTemplate(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"),
		&store.Deployment{OwnerAccountID: 1, Name: "local", ServedName: "local", ModelID: root.ID}, nil, c.templateDeploymentSpec())
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := deploy.DecodeCatalogSelection([]byte(dep.CatalogSelectionSnapshot))
	if err != nil {
		t.Fatal(err)
	}
	params := launch(snapshot, 2<<30, 3*2<<30)
	rank := c.selection.pendingRankModels[1]
	// Compare the refusal with the actual allocator for this new receiver.
	file, err := st.EnsureModelAcquisition(store.FileRef{StorageID: st.DefaultLocalStorageID(), NodeID: target.ID, ModelID: rank.ID}, store.ModelArtifactPath(rank), dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if params["model_id"] != rank.ID || params["available_bytes"] != int64(6<<30) || params["path"] != "/opt/gpuworks/models/"+file.Path {
		t.Fatalf("disk refusal %+v, allocated model=%d path=%s", params, rank.ID, file.Path)
	}
}
