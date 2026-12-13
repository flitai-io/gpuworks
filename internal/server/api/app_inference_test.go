package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

var (
	labCaller   = dto.AppPlatformCaller{InstanceID: "app-0123456789ab", Name: "lab", UserID: 4}
	otherCaller = dto.AppPlatformCaller{InstanceID: "app-ba9876543210", Name: "other"}
)

// inferenceFixture is automaticPlacementFixture, restoring the process-wide
// default image it changes so later tests' image warnings stay as shipped.
func inferenceFixture(t *testing.T) (*apiHandlers, *store.Store) {
	t.Helper()
	profile, err := deploy.ProfileForEngine("vllm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { deploy.SetDefaultImage("vllm", profile.DefaultImage) })
	return automaticPlacementFixture(t)
}

func productCode(t *testing.T, err error) string {
	t.Helper()
	var product *messages.ProductError
	if !errors.As(err, &product) {
		t.Fatalf("error %v is not a product error", err)
	}
	return product.Code()
}

// A deployment an app creates goes through the console's create with the
// console's request: naming no node places it automatically, the name and
// the served name default, and the row records the instance and the
// account in the same insert. Another instance never sees it; the
// console's refusals keep their status and code.
func TestAppInferenceCreatesDeploymentsThroughTheConsolesEntry(t *testing.T) {
	h, st := inferenceFixture(t)
	x := &AppInference{a: h}
	modelID := automaticPlacementModel(t, st)
	ctx := context.Background()
	created, err := x.CreateDeployment(ctx, labCaller, dto.DeployRequest{ModelID: modelID, Engine: "vllm", Image: "example/vllm:test", QuickParams: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Name, fmt.Sprintf("lab-m%d-", modelID)) || created.ServedName != created.Name || created.GatewayModel != created.Name ||
		created.ModelID != modelID || created.CreatedVia != "app" || created.CreatedBy == nil || created.CreatedBy.ID != 4 || created.Ready ||
		created.ConsolePath != fmt.Sprintf("/deployments?deployment=%d", created.ID) || created.DesiredState == "" {
		t.Fatalf("created = %+v", created)
	}
	row, err := st.GetDeployment(created.ID)
	if err != nil || row.AppInstanceID != labCaller.InstanceID || row.OwnerAccountID != 4 || row.NodeID == 0 {
		t.Fatalf("row = %+v %v", row, err)
	}
	if _, err := x.Deployment(ctx, otherCaller, created.ID); productCode(t, err) != messages.ErrorAppDeploymentNotFound {
		t.Fatalf("another instance read it: %v", err)
	}
	console, err := createAppTestDeployment(st, &store.Deployment{Name: "console", ModelID: modelID, ServedName: "console", State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.Deployment(ctx, labCaller, console.ID); productCode(t, err) != messages.ErrorAppDeploymentNotFound {
		t.Fatalf("a console deployment is not the app's: %v", err)
	}
	if list, err := x.Deployments(ctx, labCaller); err != nil || len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("own list = %+v %v", list, err)
	}
	if list, err := x.Deployments(ctx, otherCaller); err != nil || len(list) != 0 {
		t.Fatalf("another's list = %+v %v", list, err)
	}
	_, err = x.CreateDeployment(ctx, labCaller, dto.DeployRequest{ModelID: modelID, Engine: "vllm", Replicas: -1})
	var refused *AppInferenceError
	if !errors.As(err, &refused) || refused.StatusCode() != http.StatusBadRequest || refused.Product.Code() != messages.ErrorReplicasNegative {
		t.Fatalf("console refusal = %#v", err)
	}
	if n, _ := st.CountAppInstanceDeployments(labCaller.InstanceID); n != 1 {
		t.Fatalf("a refused create left a row: %d", n)
	}
}

// Stop, start and delete reach only the instance's own deployments, through
// the console's routes.
func TestAppInferenceManagesOnlyItsOwnDeployments(t *testing.T) {
	h, st := inferenceFixture(t)
	x := &AppInference{a: h}
	ctx := context.Background()
	created, err := x.CreateDeployment(ctx, labCaller, dto.DeployRequest{ModelID: automaticPlacementModel(t, st), Name: "mine", Engine: "vllm", Image: "example/vllm:test", QuickParams: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"stop", "start"} {
		if _, err := x.DeploymentAction(ctx, otherCaller, created.ID, action); productCode(t, err) != messages.ErrorAppDeploymentNotFound {
			t.Fatalf("another instance %s: %v", action, err)
		}
	}
	stopped, err := x.DeploymentAction(ctx, labCaller, created.ID, "stop")
	if err != nil || stopped.DesiredState != string(store.DeployStopped) {
		t.Fatalf("stop = %+v %v", stopped, err)
	}
	started, err := x.DeploymentAction(ctx, labCaller, created.ID, "start")
	if err != nil || started.DesiredState != string(store.DeployActive) {
		t.Fatalf("start = %+v %v", started, err)
	}
	if err := x.DeleteDeployment(ctx, otherCaller, created.ID); productCode(t, err) != messages.ErrorAppDeploymentNotFound {
		t.Fatalf("another instance deleted it: %v", err)
	}
	if err := x.DeleteDeployment(ctx, labCaller, created.ID); err != nil {
		t.Fatal(err)
	}
	if row, err := st.GetDeployment(created.ID); err != nil || row.State != store.DeployDeleting {
		t.Fatalf("deleted row = %+v %v", row, err)
	}
	if n, _ := st.CountAppInstanceDeployments(labCaller.InstanceID); n != 0 {
		t.Fatalf("a deployment being deleted still counts: %d", n)
	}
}

// An instance holds at most AppDeploymentsMax deployments; the limit is
// checked before the console's create runs.
func TestAppInferenceBoundsTheDeploymentsOfAnInstance(t *testing.T) {
	h, st := inferenceFixture(t)
	x := &AppInference{a: h}
	modelID := automaticPlacementModel(t, st)
	for i := 0; i < AppDeploymentsMax; i++ {
		if _, err := createAppTestDeployment(st, &store.Deployment{Name: fmt.Sprintf("d%d", i), ModelID: modelID, ServedName: fmt.Sprintf("d%d", i), State: store.DeployActive, AppInstanceID: labCaller.InstanceID}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := x.CreateDeployment(context.Background(), labCaller, dto.DeployRequest{ModelID: modelID, Engine: "vllm"})
	if productCode(t, err) != messages.ErrorAppPlatformDeploymentsLimit {
		t.Fatalf("over the limit: %v", err)
	}
	// otherCaller acts for nobody: its deployment is owned by the default
	// tenant's first administrator (AppInference.actingAccount).
	if _, _, _, err := st.EnsureAdmin("admin", "gpuworks-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	created, err := x.CreateDeployment(context.Background(), otherCaller, dto.DeployRequest{ModelID: modelID, Engine: "vllm", Image: "example/vllm:test", QuickParams: map[string]any{}})
	if err != nil {
		t.Fatalf("another instance is not bounded by lab's: %v", err)
	}
	row, err := st.GetDeployment(created.ID)
	if err != nil || row.OwnerAccountID == 0 || row.AppInstanceID != otherCaller.InstanceID {
		t.Fatalf("row = %+v %v", row, err)
	}
}

// A benchmark an app starts goes through the console's create handler as a
// managed target, recording the instance and the account; the run answers
// its best point in full, and only its instance reads or cancels it.
func TestAppInferenceBenchmarksDeployments(t *testing.T) {
	st, err := store.Open("file:app_inference_bench?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("bench-node", store.HashToken("token"), "bench-node")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := createAppTestDeployment(st, &store.Deployment{Name: "chat", ModelID: benchmarkChatModel(t, st, "chat").ID, ServedName: "chat", State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&store.Instance{UUID: "chat-0", DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 31001, GPUIndexes: `[0]`}); err != nil {
		t.Fatal(err)
	}
	box, _ := auth.NewSecretbox("app-inference")
	h := &apiHandlers{d: Deps{Store: st, AISecretbox: box, Server: StaticServerSettings{Loopback: "http://127.0.0.1:1"}}}
	x := &AppInference{a: h}
	ctx := context.Background()
	req := dto.AppPlatformBenchmarkRequest{Name: "perf", DeploymentID: dep.ID, LoadOrigin: node.UUID, Mode: "grid",
		Dataset: json.RawMessage(`{"kind":"random","input_tokens":8,"output_tokens":4}`), Search: json.RawMessage(`{"concurrency":[1],"isl":[8],"osl":[4],"requests_per_point_multiplier":1}`), AllowConflict: true}
	run, err := x.CreateBenchmark(ctx, labCaller, req)
	if err != nil {
		t.Fatal(err)
	}
	if run.Name != "perf" || run.DeploymentID != dep.ID || run.CreatedVia != "app" || run.CreatedBy == nil || run.CreatedBy.ID != 4 ||
		run.ConsolePath != fmt.Sprintf("/evaluations/%d", run.ID) || run.BestPoint != nil {
		t.Fatalf("run = %+v", run)
	}
	row, err := st.GetBenchmarkRun(run.ID)
	if err != nil || row.AppInstanceID != labCaller.InstanceID || row.CreatedBy != 4 || row.TargetKind != "instance" {
		t.Fatalf("row = %+v %v", row, err)
	}
	if _, err := x.Benchmark(ctx, otherCaller, run.ID); productCode(t, err) != messages.ErrorAppBenchmarkNotFound {
		t.Fatalf("another instance read it: %v", err)
	}
	if _, err := x.CancelBenchmark(ctx, otherCaller, run.ID); productCode(t, err) != messages.ErrorAppBenchmarkNotFound {
		t.Fatalf("another instance canceled it: %v", err)
	}
	if list, err := x.Benchmarks(ctx, labCaller); err != nil || len(list) != 1 || list[0].ID != run.ID {
		t.Fatalf("own list = %+v %v", list, err)
	}
	// Left out, the run measures the leader instance from its node; through
	// the gateway (an account's path) is refused.
	defaulted := req
	defaulted.LoadOrigin = ""
	if run, err := x.CreateBenchmark(ctx, labCaller, defaulted); err != nil {
		t.Fatal(err)
	} else if row, _ := st.GetBenchmarkRun(run.ID); row.LoadOrigin != node.UUID || row.InstanceUUID != "chat-0" {
		t.Fatalf("defaulted origin = %+v", row)
	}
	// A model registered from a node's directory has no repository: the
	// run reads the tokenizer in the model's own directory on its node.
	local, err := st.UpsertModel(&store.Model{Source: "local", SourceID: "app:" + labCaller.InstanceID + "/ft", Name: "ft", Operations: `[{"type":"openai.chat"}]`})
	if err != nil {
		t.Fatal(err)
	}
	storages, err := st.ListStorages()
	if err != nil || len(storages) == 0 {
		t.Fatalf("storages = %v %v", storages, err)
	}
	if _, err := st.UpsertModelFile(&store.ModelFile{ModelID: local.ID, NodeID: node.ID, StorageID: storages[0].ID, State: proto.MFRegistered, Path: "/data/runs/j1/merged"}); err != nil {
		t.Fatal(err)
	}
	ftDep, err := createAppTestDeployment(st, &store.Deployment{Name: "ft", ModelID: local.ID, ServedName: "ft", State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&store.Instance{UUID: "ft-0", DeploymentID: ftDep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 31002, GPUIndexes: `[1]`}); err != nil {
		t.Fatal(err)
	}
	ftReq := defaulted
	ftReq.DeploymentID = ftDep.ID
	if run, err := x.CreateBenchmark(ctx, labCaller, ftReq); err != nil {
		t.Fatal(err)
	} else if row, _ := st.GetBenchmarkRun(run.ID); row.TokenizerRef != "/data/runs/j1/merged/tokenizer.json" {
		t.Fatalf("local model tokenizer = %q", row.TokenizerRef)
	}
	viaServer := req
	viaServer.LoadOrigin = "server"
	if _, err := x.CreateBenchmark(ctx, labCaller, viaServer); productCode(t, err) != messages.ErrorFieldInvalid {
		t.Fatalf("server origin: %v", err)
	}
	// A run of a deployment that does not exist is the console's refusal.
	missing := req
	missing.DeploymentID = 999
	missing.LoadOrigin = ""
	if _, err := x.CreateBenchmark(ctx, labCaller, missing); !errors.As(err, new(*AppInferenceError)) {
		t.Fatalf("no leader: %v", err)
	}
	missing.LoadOrigin = node.UUID
	_, err = x.CreateBenchmark(ctx, labCaller, missing)
	var refused *AppInferenceError
	if !errors.As(err, &refused) || refused.StatusCode() < 400 || refused.StatusCode() >= 500 {
		t.Fatalf("missing deployment = %#v", err)
	}
	// The best point is answered in full.
	if err := st.InTenant(store.DefaultTenantID).UpsertBenchmarkPoint(&store.BenchmarkPoint{RunID: run.ID, Seq: 1, Concurrency: 1, State: "done", Success: 9, Errors: 1,
		OutputTput: 410.5, RequestTput: 3.1, TotalTput: 900, P50TTFT: 120, P99TTFT: 300, P50TPOT: 9.5, P99TPOT: 14, P50Latency: 2100, P99Latency: 3300}); err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyBenchmarkStatus(node.ID, proto.BenchmarkStatus{ID: run.ID, State: "done", StopReason: proto.BenchmarkStopGridExhausted}); err != nil {
		t.Fatal(err)
	}
	got, err := x.Benchmark(ctx, labCaller, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := dto.AppPlatformBenchmarkPoint{Seq: 1, Concurrency: 1, Success: 9, Errors: 1, RequestTput: 3.1, OutputTput: 410.5, TotalTput: 900,
		P50TTFT: 120, P99TTFT: 300, P50TPOT: 9.5, P99TPOT: 14, P50Latency: 2100, P99Latency: 3300}
	if got.State != "done" || got.Points != 1 || got.BestPoint == nil || *got.BestPoint != want {
		t.Fatalf("finished run = %+v best %+v", got, got.BestPoint)
	}
	if done, err := x.CancelBenchmark(ctx, labCaller, run.ID); err != nil || done.State != "done" {
		t.Fatalf("cancel of a finished run = %+v %v", done, err)
	}
	// At most AppBenchmarksActiveMax runs that have not ended.
	for i := 0; i < AppBenchmarksActiveMax; i++ {
		if _, err := st.InTenant(store.DefaultTenantID).CreateBenchmarkRun(&store.BenchmarkRun{Name: "busy", TargetKind: "instance", DeploymentID: dep.ID, State: "running", AppInstanceID: labCaller.InstanceID}, store.BenchmarkConflictStart); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := x.CreateBenchmark(ctx, labCaller, req); productCode(t, err) != messages.ErrorAppPlatformBenchmarksLimit {
		t.Fatalf("over the limit: %v", err)
	}
}

// The directory lists every model and deployment the console lists, with
// the console's filter, bounded.
func TestAppInferenceDirectory(t *testing.T) {
	h, st := inferenceFixture(t)
	x := &AppInference{a: h}
	modelID := automaticPlacementModel(t, st)
	if _, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/other", Revision: "main", Name: "other"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alpha", "beta", "gamma"} {
		if _, err := createAppTestDeployment(st, &store.Deployment{Name: name, ModelID: modelID, ServedName: name, State: store.DeployActive}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	models, err := x.DirectoryModels(ctx, "auto-place", 10)
	if err != nil || models.Total != 1 || len(models.Items) != 1 || models.Items[0].ID != modelID || models.Items[0].Nodes == nil || models.Truncated {
		t.Fatalf("models = %+v %v", models, err)
	}
	all, err := x.DirectoryModels(ctx, "", 1)
	if err != nil || all.Total != 2 || len(all.Items) != 1 || !all.Truncated {
		t.Fatalf("bounded models = %+v %v", all, err)
	}
	deps, err := x.DirectoryDeployments(ctx, "", 2)
	if err != nil || deps.Total != 3 || len(deps.Items) != 2 || !deps.Truncated || deps.Items[0].ModelID != modelID || deps.Items[0].Ready {
		t.Fatalf("deployments = %+v %v", deps, err)
	}
	one, err := x.DirectoryDeployments(ctx, "beta", 10)
	if err != nil || one.Total != 1 || one.Items[0].Name != "beta" || one.Items[0].ServedName != "beta" {
		t.Fatalf("filtered = %+v %v", one, err)
	}
}

// createAppTestDeployment writes d in the default tenant, owned by account 1
// unless it names an owner.
func createAppTestDeployment(st *store.Store, d *store.Deployment) (*store.Deployment, error) {
	if d.OwnerAccountID == 0 {
		d.OwnerAccountID = 1
	}
	return st.InTenant(store.DefaultTenantID).CreateDeploymentWithRequirements(d, nil)
}
