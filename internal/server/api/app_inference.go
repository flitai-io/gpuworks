package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// AppInference is the built-in inference side as the platform API for
// apps reaches it (package appplatform; ADR 0151): an app instance deploys
// platform models and manages the deployments it created, benchmarks
// deployments, and reads the directory of models and deployments. Every
// write goes through the console's own entry (deployment.Service for a
// create, the console's handlers for the rest), so an app's request is
// checked by the same rules as an administrator's; the row records the
// instance in the same insert, and the instance reaches only its own.
type AppInference struct{ a *apiHandlers }

// Limits of what one instance holds through the platform API.
const (
	// AppDeploymentsMax bounds the deployments an instance created that are
	// not being deleted; appDeploymentsListed the newest of them a list
	// answers.
	AppDeploymentsMax    = 32
	appDeploymentsListed = 64
	// AppBenchmarksActiveMax bounds the benchmark runs an instance started
	// that have not ended; appBenchmarksListed the newest a list answers.
	AppBenchmarksActiveMax = 4
	appBenchmarksListed    = 64
	// AppDirectoryMax bounds one directory listing.
	AppDirectoryMax = 200
)

// AppInferenceError is a refusal of a console route the platform API
// reached: its status and its product error, as the console answers them.
type AppInferenceError struct {
	Status  int
	Product *messages.ProductError
}

func (e *AppInferenceError) Error() string   { return e.Product.Error() }
func (e *AppInferenceError) Unwrap() error   { return e.Product }
func (e *AppInferenceError) StatusCode() int { return e.Status }

// consoleRefusal turns what a console handler wrote into an error: the
// body's code, text and params, under the status it wrote.
func consoleRefusal(status int, body []byte) error {
	var b struct {
		Error  string         `json:"error"`
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	}
	_ = json.Unmarshal(body, &b)
	if b.Code == "" {
		b.Code = messages.ErrorInternal
		if status >= 400 && status < 500 {
			b.Code = messages.ErrorBadRequest
		}
	}
	if b.Error == "" {
		b.Error = http.StatusText(status)
	}
	return &AppInferenceError{Status: status, Product: messages.NewProductError(b.Code, b.Error, b.Params)}
}

// call runs a console handler in process on a request to target with body,
// the route's {id} set to id when it is not empty, and returns what it
// wrote. The context carries what the handler reads besides the request
// (appBenchmarkOriginKey).
func (x *AppInference) call(ctx context.Context, h http.HandlerFunc, method, target, id string, body []byte) (int, []byte) {
	rctx := chi.NewRouteContext()
	if id != "" {
		rctx.URLParams.Add("id", id)
	}
	ctx = context.WithValue(ctx, chi.RouteCtxKey, rctx)
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return http.StatusInternalServerError, nil
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := &capturedResponse{header: http.Header{}, status: http.StatusOK}
	h(w, req)
	return w.status, w.body.Bytes()
}

func (x *AppInference) user(id uint) *dto.AppPlatformUser {
	if id == 0 {
		return nil
	}
	u, err := x.a.d.Store.UserByID(id)
	if err != nil {
		return &dto.AppPlatformUser{ID: id}
	}
	return &dto.AppPlatformUser{ID: id, Username: u.Username}
}

func deploymentNotFound(c dto.AppPlatformCaller, id uint) error {
	return messages.NewProductError(messages.ErrorAppDeploymentNotFound, "instance "+c.Name+" created no deployment "+strconv.FormatUint(uint64(id), 10),
		map[string]any{"name": c.Name, "id": id})
}

// CreateDeployment creates a deployment of the console's create request
// for c (deployment.Service.CreateFor). A request that names no node is
// placed automatically, as the console's "deploy this model" does; the name
// defaults to one made of the instance's name and the model, and the
// served name to the name.
func (x *AppInference) CreateDeployment(ctx context.Context, c dto.AppPlatformCaller, req dto.DeployRequest) (dto.AppPlatformDeployment, error) {
	n, err := x.a.d.Store.CountAppInstanceDeployments(c.InstanceID)
	if err != nil {
		return dto.AppPlatformDeployment{}, err
	}
	if n >= AppDeploymentsMax {
		return dto.AppPlatformDeployment{}, messages.NewProductError(messages.ErrorAppPlatformDeploymentsLimit,
			"instance "+c.Name+" already has "+strconv.Itoa(AppDeploymentsMax)+" deployments", map[string]any{"name": c.Name, "limit": AppDeploymentsMax})
	}
	if strings.TrimSpace(req.PlacementMode) == "" && req.NodeUUID == "" && len(req.NodeUUIDs) == 0 {
		req.PlacementMode = "auto"
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = c.Name + "-m" + strconv.FormatUint(uint64(req.ModelID), 10) + "-" + randomHex(3)
	}
	if strings.TrimSpace(req.ServedName) == "" {
		req.ServedName = req.Name
	}
	account, err := x.actingAccount(c)
	if err != nil {
		return dto.AppPlatformDeployment{}, err
	}
	caller := deployment.Caller{Tenant: store.DefaultTenantID, Account: account}
	created, err := x.a.deployments().CreateFor(ctx, caller, req, deployment.Origin{AppInstanceID: c.InstanceID})
	if err != nil {
		w := &capturedResponse{header: http.Header{}, status: http.StatusOK}
		writeUseCaseErr(w, err)
		return dto.AppPlatformDeployment{}, consoleRefusal(w.status, w.body.Bytes())
	}
	return x.Deployment(ctx, c, created.Deployment.ID)
}

// ownDeployment is deployment id when c created it.
func (x *AppInference) ownDeployment(c dto.AppPlatformCaller, id uint) (*store.Deployment, error) {
	dep, err := x.a.d.Store.GetDeployment(id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && dep.AppInstanceID != c.InstanceID) {
		return nil, deploymentNotFound(c, id)
	}
	return dep, err
}

// Deployment is deployment id of c as the console's detail reads it.
func (x *AppInference) Deployment(ctx context.Context, c dto.AppPlatformCaller, id uint) (dto.AppPlatformDeployment, error) {
	dep, err := x.ownDeployment(c, id)
	if err != nil {
		return dto.AppPlatformDeployment{}, err
	}
	insts, err := x.a.d.Store.InstancesForDeployment(dep.ID)
	if err != nil {
		return dto.AppPlatformDeployment{}, err
	}
	rows, err := deployment.NewStoreRowsWithConnections(x.a.d.Store, x.a.d.Preparation, x.a.d.Online).WithImageTransfers(dep, len(insts))
	if err != nil {
		return dto.AppPlatformDeployment{}, err
	}
	d := x.a.deploymentDTOWithInstances(rows, dep, true, insts)
	ready := 0
	if d.ReadyReplicas != nil {
		ready = *d.ReadyReplicas
	}
	return dto.AppPlatformDeployment{
		ID: d.ID, Name: d.Name, ServedName: d.ServedName, GatewayModel: d.ServedName, ModelID: d.ModelID, ModelName: d.ModelName,
		State: d.State, DesiredState: d.DesiredState, Ready: d.State == "running" && ready > 0, Replicas: d.Replicas, ReadyReplicas: ready,
		ConsolePath: "/deployments?deployment=" + strconv.FormatUint(uint64(d.ID), 10), CreatedVia: "app",
		CreatedBy: x.user(dep.OwnerAccountID), CreatedAt: d.CreatedAt,
	}, nil
}

// Deployments are the deployments c created, newest first.
func (x *AppInference) Deployments(ctx context.Context, c dto.AppPlatformCaller) ([]dto.AppPlatformDeployment, error) {
	ids, err := x.a.d.Store.AppInstanceDeploymentIDs(c.InstanceID, appDeploymentsListed)
	if err != nil {
		return nil, err
	}
	out := make([]dto.AppPlatformDeployment, 0, len(ids))
	for _, id := range ids {
		d, err := x.Deployment(ctx, c, id)
		var product *messages.ProductError
		if errors.As(err, &product) && product.Code() == messages.ErrorAppDeploymentNotFound {
			continue // deleted since the list was read
		}
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// DeploymentAction stops or starts deployment id of c through the
// console's route, and answers the deployment.
func (x *AppInference) DeploymentAction(ctx context.Context, c dto.AppPlatformCaller, id uint, action string) (dto.AppPlatformDeployment, error) {
	if _, err := x.ownDeployment(c, id); err != nil {
		return dto.AppPlatformDeployment{}, err
	}
	h := x.a.stopDeployment
	if action == "start" {
		h = x.a.startDeployment
	}
	sid := strconv.FormatUint(uint64(id), 10)
	if status, body := x.call(ctx, h, http.MethodPost, "/api/v1/deployments/"+sid+"/"+action, sid, nil); status >= 300 {
		return dto.AppPlatformDeployment{}, consoleRefusal(status, body)
	}
	return x.Deployment(ctx, c, id)
}

// DeleteDeployment deletes deployment id of c through the console's route
// (not forced: the node stops it first).
func (x *AppInference) DeleteDeployment(ctx context.Context, c dto.AppPlatformCaller, id uint) error {
	if _, err := x.ownDeployment(c, id); err != nil {
		return err
	}
	sid := strconv.FormatUint(uint64(id), 10)
	if status, body := x.call(ctx, x.a.deleteDeployment, http.MethodDelete, "/api/v1/deployments/"+sid, sid, nil); status >= 300 {
		return consoleRefusal(status, body)
	}
	return nil
}

// appBenchmarkOriginKey carries the instance a benchmark run is created
// for into the console's create handler. A context value, so no client can
// set it.
type appBenchmarkOriginKey struct{}

// appBenchmarkOrigin is who createBenchmark records the run for: the
// instance and account an app request carries; zero for the console.
func appBenchmarkOrigin(r *http.Request) dto.AppPlatformCaller {
	c, _ := r.Context().Value(appBenchmarkOriginKey{}).(dto.AppPlatformCaller)
	return c
}

func benchmarkNotFound(c dto.AppPlatformCaller, id uint) error {
	return messages.NewProductError(messages.ErrorAppBenchmarkNotFound, "instance "+c.Name+" started no benchmark run "+strconv.FormatUint(uint64(id), 10),
		map[string]any{"name": c.Name, "id": id})
}

// CreateBenchmark starts a benchmark of a deployment for c through the
// console's create handler, as a managed target (target_kind "instance").
func (x *AppInference) CreateBenchmark(ctx context.Context, c dto.AppPlatformCaller, req dto.AppPlatformBenchmarkRequest) (dto.AppPlatformBenchmark, error) {
	n, err := x.a.d.Store.CountAppInstanceActiveBenchmarks(c.InstanceID)
	if err != nil {
		return dto.AppPlatformBenchmark{}, err
	}
	if n >= AppBenchmarksActiveMax {
		return dto.AppPlatformBenchmark{}, messages.NewProductError(messages.ErrorAppPlatformBenchmarksLimit,
			"instance "+c.Name+" already has "+strconv.Itoa(AppBenchmarksActiveMax)+" benchmark runs that have not ended", map[string]any{"name": c.Name, "limit": AppBenchmarksActiveMax})
	}
	// Measuring through the gateway calls it as the signed-in account (the
	// console re-signs the session); an app has none, so its runs measure
	// the deployment's leader instance directly, from that instance's node
	// unless the request names another node.
	switch strings.TrimSpace(req.LoadOrigin) {
	case "server":
		return dto.AppPlatformBenchmark{}, messages.NewProductError(messages.ErrorFieldInvalid, "load_origin server measures through the gateway as an account; an app names a node or leaves it out",
			map[string]any{"field": "load_origin", "detail": "must be a node UUID or left out"})
	case "", "auto":
		node, err := x.leaderNode(req.DeploymentID)
		if err != nil {
			return dto.AppPlatformBenchmark{}, err
		}
		req.LoadOrigin = node
	}
	if strings.TrimSpace(req.TokenizerRef) == "" && strings.TrimSpace(req.TokenizerSource) == "" {
		req.TokenizerRef = x.localTokenizer(req.DeploymentID, req.LoadOrigin)
	}
	body, err := json.Marshal(struct {
		dto.AppPlatformBenchmarkRequest
		TargetKind string `json:"target_kind"`
	}{req, "instance"})
	if err != nil {
		return dto.AppPlatformBenchmark{}, err
	}
	status, out := x.call(context.WithValue(ctx, appBenchmarkOriginKey{}, c), x.a.createBenchmark, http.MethodPost, "/api/v1/benchmarks", "", body)
	if status >= 300 {
		return dto.AppPlatformBenchmark{}, consoleRefusal(status, out)
	}
	var created struct {
		ID uint `json:"id"`
	}
	if err := json.Unmarshal(out, &created); err != nil || created.ID == 0 {
		return dto.AppPlatformBenchmark{}, errors.New("the benchmark create answered no run")
	}
	return x.Benchmark(ctx, c, created.ID)
}

// leaderNode is the node of deployment id's leader instance: running,
// awake, rank 0, answering (the decode role of a PD deployment). The
// console's create refuses the run the same way when there is none.
func (x *AppInference) leaderNode(id uint) (string, error) {
	insts, err := x.a.d.Store.InstancesForDeployment(id)
	if err != nil {
		return "", err
	}
	for i := range insts {
		inst := &insts[i]
		if inst.State != proto.InstRunning || planning.InstanceAsleep(inst) || inst.Headless || inst.APIPort == 0 || inst.NodeRank != 0 ||
			(inst.Role != "" && inst.Role != pdmode.RoleDecode) {
			continue
		}
		if node, err := x.a.d.Store.NodeByID(inst.NodeID); err == nil {
			return node.UUID, nil
		}
	}
	return "", &AppInferenceError{Status: http.StatusConflict, Product: messages.NewProductError(ErrorBenchmarkLeaderNotRunning,
		"target deployment leader is not awake and running", nil)}
}

// localTokenizer is the tokenizer of deployment id's model on node
// nodeUUID when the model has no repository the console would name (a
// directory registered on a node, as an app's merged weights are): the
// tokenizer.json in the model's own directory there. Empty otherwise, and
// the console's create decides as it always does.
func (x *AppInference) localTokenizer(id uint, nodeUUID string) string {
	dep, err := x.a.d.Store.GetDeployment(id)
	if err != nil {
		return ""
	}
	model, err := x.a.d.Store.GetModel(dep.ModelID)
	if err != nil || tokenizerRefForModel(model) != "" {
		return ""
	}
	node, err := x.a.d.Store.NodeByUUID(nodeUUID)
	if err != nil {
		return ""
	}
	mf, err := x.a.d.Store.ModelFileByModelNode(model.ID, node.ID)
	if err != nil || !proto.ModelFileStateReady(mf.State) || strings.TrimSpace(mf.Path) == "" {
		return ""
	}
	return path.Join(mf.Path, "tokenizer.json")
}

// Benchmark is benchmark run id of c with its best point.
func (x *AppInference) Benchmark(_ context.Context, c dto.AppPlatformCaller, id uint) (dto.AppPlatformBenchmark, error) {
	run, err := x.a.d.Store.GetBenchmarkRun(id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && run.AppInstanceID != c.InstanceID) {
		return dto.AppPlatformBenchmark{}, benchmarkNotFound(c, id)
	}
	if err != nil {
		return dto.AppPlatformBenchmark{}, err
	}
	ds, err := x.a.benchmarkDTOs([]store.BenchmarkRun{*run}, true)
	if err != nil {
		return dto.AppPlatformBenchmark{}, err
	}
	d := ds[0]
	out := dto.AppPlatformBenchmark{
		ID: d.ID, Name: d.Name, DeploymentID: d.DeploymentID, State: d.State, Failure: d.Failure, Error: d.Error, Mode: d.Mode,
		Points: len(d.Points), ConsolePath: "/benchmarks/" + strconv.FormatUint(uint64(d.ID), 10), CreatedVia: "app",
		CreatedBy: x.user(run.CreatedBy), CreatedAt: d.CreatedAt, StartedAt: d.StartedAt, EndedAt: d.EndedAt,
	}
	if d.BestPoint != nil {
		for _, p := range d.Points {
			if p.Seq == d.BestPoint.Seq {
				out.BestPoint = &dto.AppPlatformBenchmarkPoint{Seq: p.Seq, Concurrency: p.Concurrency, RequestRate: p.RequestRate,
					Success: p.Success, Errors: p.Errors, RequestTput: p.RequestTput, OutputTput: p.OutputTput, TotalTput: p.TotalTput,
					P50TTFT: p.P50TTFT, P99TTFT: p.P99TTFT, P50TPOT: p.P50TPOT, P99TPOT: p.P99TPOT, P50Latency: p.P50Latency, P99Latency: p.P99Latency}
			}
		}
	}
	return out, nil
}

// Benchmarks are the benchmark runs c started, newest first.
func (x *AppInference) Benchmarks(ctx context.Context, c dto.AppPlatformCaller) ([]dto.AppPlatformBenchmark, error) {
	ids, err := x.a.d.Store.AppInstanceBenchmarkIDs(c.InstanceID, appBenchmarksListed)
	if err != nil {
		return nil, err
	}
	out := make([]dto.AppPlatformBenchmark, 0, len(ids))
	for _, id := range ids {
		b, err := x.Benchmark(ctx, c, id)
		var product *messages.ProductError
		if errors.As(err, &product) && product.Code() == messages.ErrorAppBenchmarkNotFound {
			continue // deleted since the list was read
		}
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// CancelBenchmark cancels benchmark run id of c through the console's
// route and answers the run.
func (x *AppInference) CancelBenchmark(ctx context.Context, c dto.AppPlatformCaller, id uint) (dto.AppPlatformBenchmark, error) {
	if _, err := x.Benchmark(ctx, c, id); err != nil {
		return dto.AppPlatformBenchmark{}, err
	}
	sid := strconv.FormatUint(uint64(id), 10)
	if status, body := x.call(ctx, x.a.cancelBenchmark, http.MethodPost, "/api/v1/benchmarks/"+sid+"/cancel", sid, nil); status >= 300 {
		return dto.AppPlatformBenchmark{}, consoleRefusal(status, body)
	}
	return x.Benchmark(ctx, c, id)
}

// DirectoryModels lists the platform's models matching q (the console's
// model list filter), at most limit, with the nodes holding each one's files.
func (x *AppInference) DirectoryModels(ctx context.Context, q string, limit int) (dto.AppPlatformDirectory[dto.AppPlatformDirectoryModel], error) {
	out := dto.AppPlatformDirectory[dto.AppPlatformDirectoryModel]{Items: []dto.AppPlatformDirectoryModel{}}
	query := url.Values{}
	if q != "" {
		query.Set("q", q)
	}
	status, body := x.call(ctx, x.a.listModels, http.MethodGet, "/api/v1/models?"+query.Encode(), "", nil)
	if status >= 300 {
		return out, consoleRefusal(status, body)
	}
	var page dto.List[dto.Model]
	if err := json.Unmarshal(body, &page); err != nil {
		return out, err
	}
	out.Total = len(page.Items)
	for _, m := range page.Items {
		if len(out.Items) == limit {
			out.Truncated = true
			break
		}
		item := dto.AppPlatformDirectoryModel{ID: m.ID, Name: m.Name, SourceID: m.SourceID, Nodes: []dto.AppPlatformNodeName{}}
		for _, n := range m.Nodes {
			if proto.ModelFileStateReady(n.State) {
				item.Nodes = append(item.Nodes, dto.AppPlatformNodeName{UUID: n.NodeUUID, Name: n.NodeName})
			}
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

// DirectoryDeployments lists the platform's deployments matching q (the
// console's deployment list filter), newest first, at most limit.
func (x *AppInference) DirectoryDeployments(ctx context.Context, q string, limit int) (dto.AppPlatformDirectory[dto.AppPlatformDirectoryDeployment], error) {
	out := dto.AppPlatformDirectory[dto.AppPlatformDirectoryDeployment]{Items: []dto.AppPlatformDirectoryDeployment{}}
	query := url.Values{"page": {"1"}, "page_size": {strconv.Itoa(limit)}}
	if q != "" {
		query.Set("q", q)
	}
	status, body := x.call(ctx, x.a.listDeployments, http.MethodGet, "/api/v1/deployments?"+query.Encode(), "", nil)
	if status >= 300 {
		return out, consoleRefusal(status, body)
	}
	var page dto.DeploymentPage
	if err := json.Unmarshal(body, &page); err != nil {
		return out, err
	}
	for _, d := range page.Items {
		ready := d.ReadyReplicas != nil && *d.ReadyReplicas > 0 && d.State == "running"
		out.Items = append(out.Items, dto.AppPlatformDirectoryDeployment{ID: d.ID, Name: d.Name, ServedName: d.ServedName, ModelID: d.ModelID, State: d.State, Ready: ready})
	}
	out.Total, out.Truncated = page.Total, page.Total > len(out.Items)
	return out, nil
}

// randomHex is n random bytes in hex.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// actingAccount is the account a deployment an app creates is owned by: the
// one the app acted for (X-GPUWorks-On-Behalf-Of), else the default tenant's
// first administrator, since apps are platform data an administrator manages
// and a deployment is always some account's (ADR 0099 decision 3).
func (x *AppInference) actingAccount(c dto.AppPlatformCaller) (uint, error) {
	if c.UserID != 0 {
		return c.UserID, nil
	}
	users, err := x.a.d.Store.InTenant(store.DefaultTenantID).ListUsers()
	if err != nil {
		return 0, err
	}
	for _, u := range users {
		if u.IsAdmin() {
			return u.ID, nil
		}
	}
	return 0, errors.New("the default tenant has no administrator to own the deployment")
}
