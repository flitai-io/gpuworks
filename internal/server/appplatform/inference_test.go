package appplatform

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// fakeInference records each call as "method instance user args" and
// answers what it is told; err fails every call.
type fakeInference struct {
	mu    sync.Mutex
	calls []string
	err   error
	req   dto.DeployRequest
	bench dto.AppPlatformBenchmarkRequest
}

func (f *fakeInference) record(c dto.AppPlatformCaller, s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s+" "+c.InstanceID+" "+c.Name+" "+strconv.FormatUint(uint64(c.UserID), 10))
	return f.err
}

func (f *fakeInference) CreateDeployment(_ context.Context, c dto.AppPlatformCaller, req dto.DeployRequest) (dto.AppPlatformDeployment, error) {
	f.req = req
	return dto.AppPlatformDeployment{ID: 7, Name: req.Name}, f.record(c, "create-deployment")
}
func (f *fakeInference) Deployments(_ context.Context, c dto.AppPlatformCaller) ([]dto.AppPlatformDeployment, error) {
	return []dto.AppPlatformDeployment{{ID: 7}}, f.record(c, "deployments")
}
func (f *fakeInference) Deployment(_ context.Context, c dto.AppPlatformCaller, id uint) (dto.AppPlatformDeployment, error) {
	return dto.AppPlatformDeployment{ID: id}, f.record(c, "deployment "+strconv.Itoa(int(id)))
}
func (f *fakeInference) DeploymentAction(_ context.Context, c dto.AppPlatformCaller, id uint, action string) (dto.AppPlatformDeployment, error) {
	return dto.AppPlatformDeployment{ID: id}, f.record(c, action+" "+strconv.Itoa(int(id)))
}
func (f *fakeInference) DeleteDeployment(_ context.Context, c dto.AppPlatformCaller, id uint) error {
	return f.record(c, "delete "+strconv.Itoa(int(id)))
}
func (f *fakeInference) CreateBenchmark(_ context.Context, c dto.AppPlatformCaller, req dto.AppPlatformBenchmarkRequest) (dto.AppPlatformBenchmark, error) {
	f.bench = req
	return dto.AppPlatformBenchmark{ID: 3, Name: req.Name}, f.record(c, "create-benchmark")
}
func (f *fakeInference) Benchmarks(_ context.Context, c dto.AppPlatformCaller) ([]dto.AppPlatformBenchmark, error) {
	return nil, f.record(c, "benchmarks")
}
func (f *fakeInference) Benchmark(_ context.Context, c dto.AppPlatformCaller, id uint) (dto.AppPlatformBenchmark, error) {
	return dto.AppPlatformBenchmark{ID: id}, f.record(c, "benchmark "+strconv.Itoa(int(id)))
}
func (f *fakeInference) CancelBenchmark(_ context.Context, c dto.AppPlatformCaller, id uint) (dto.AppPlatformBenchmark, error) {
	return dto.AppPlatformBenchmark{ID: id}, f.record(c, "cancel-benchmark "+strconv.Itoa(int(id)))
}
func (f *fakeInference) DirectoryModels(_ context.Context, q string, limit int) (dto.AppPlatformDirectory[dto.AppPlatformDirectoryModel], error) {
	return dto.AppPlatformDirectory[dto.AppPlatformDirectoryModel]{Items: []dto.AppPlatformDirectoryModel{}},
		f.record(dto.AppPlatformCaller{}, "directory-models "+q+" "+strconv.Itoa(limit))
}
func (f *fakeInference) DirectoryDeployments(_ context.Context, q string, limit int) (dto.AppPlatformDirectory[dto.AppPlatformDirectoryDeployment], error) {
	return dto.AppPlatformDirectory[dto.AppPlatformDirectoryDeployment]{Items: []dto.AppPlatformDirectoryDeployment{}},
		f.record(dto.AppPlatformCaller{}, "directory-deployments "+q+" "+strconv.Itoa(limit))
}

// inferenceRig is a rig whose instance declares and was granted the three
// members of the inference side.
func inferenceRig(t *testing.T) (*rig, *fakeInference) {
	t.Helper()
	r := newRig(t)
	party := r.party
	party.DeclaresPlatform = []string{appspec.PlatformDeployments, appspec.PlatformBenchmarks, appspec.PlatformRead}
	party.PlatformInference = party.DeclaresPlatform
	r.party, r.parties[instID] = party, party
	f := &fakeInference{}
	r.h.SetInference(f)
	return r, f
}

// Every route of the inference side reaches it with the caller's own
// instance; bodies are read strictly and the directory is bounded.
func TestInferenceRoutesAreScopedToTheCaller(t *testing.T) {
	r, f := inferenceRig(t)
	own := " " + instID + " " + instName + " 0"
	for _, tc := range []struct {
		method, path, body string
		status             int
		call               string
	}{
		{http.MethodPost, "/platform/v1/deployments", `{"model_id":12,"engine":"vllm","container_overrides":{"command_mode":"engine"}}`, 201, "create-deployment" + own},
		{http.MethodGet, "/platform/v1/deployments", "", 200, "deployments" + own},
		{http.MethodGet, "/platform/v1/deployments/7", "", 200, "deployment 7" + own},
		{http.MethodPost, "/platform/v1/deployments/7/stop", "", 200, "stop 7" + own},
		{http.MethodPost, "/platform/v1/deployments/7/start", "", 200, "start 7" + own},
		{http.MethodDelete, "/platform/v1/deployments/7", "", 204, "delete 7" + own},
		{http.MethodPost, "/platform/v1/benchmarks", `{"name":"b","deployment_id":7,"search":{"concurrency":[1,2]}}`, 202, "create-benchmark" + own},
		{http.MethodGet, "/platform/v1/benchmarks", "", 200, "benchmarks" + own},
		{http.MethodGet, "/platform/v1/benchmarks/3", "", 200, "benchmark 3" + own},
		{http.MethodPost, "/platform/v1/benchmarks/3/cancel", "", 200, "cancel-benchmark 3" + own},
		{http.MethodGet, "/platform/v1/directory/models?q=qwen&limit=5", "", 200, "directory-models qwen 5   0"},
		{http.MethodGet, "/platform/v1/directory/deployments", "", 200, "directory-deployments  100   0"},
	} {
		before := len(f.calls)
		rec := r.do(t, tc.method, tc.path, r.token, tc.body, nil)
		if rec.Code != tc.status || len(f.calls) != before+1 || f.calls[before] != tc.call {
			t.Fatalf("%s %s: %d %s calls %q", tc.method, tc.path, rec.Code, rec.Body, f.calls[before:])
		}
	}
	if f.req.ModelID != 12 || f.req.Engine != "vllm" || f.req.ContainerOverrides["command_mode"] != "engine" {
		t.Fatalf("deploy request = %+v", f.req)
	}
	if f.bench.DeploymentID != 7 || string(f.bench.Search) != `{"concurrency":[1,2]}` {
		t.Fatalf("benchmark request = %+v", f.bench)
	}
	for _, tc := range []struct{ method, path, body, code string }{
		{http.MethodPost, "/platform/v1/deployments", `{"model_id":12,"surprise":1}`, messages.ErrorBadRequest},
		{http.MethodPost, "/platform/v1/deployments", `{}`, messages.ErrorFieldInvalid},
		{http.MethodPost, "/platform/v1/benchmarks", `{"name":"b"}`, messages.ErrorFieldInvalid},
		// What only an administrator's session may choose is not in the request.
		{http.MethodPost, "/platform/v1/benchmarks", `{"name":"b","deployment_id":7,"base_url":"http://x"}`, messages.ErrorBadRequest},
		{http.MethodPost, "/platform/v1/benchmarks", `{"name":"b","deployment_id":7,"priority_class":"gold"}`, messages.ErrorBadRequest},
		{http.MethodGet, "/platform/v1/deployments/x", "", messages.ErrorFieldInvalid},
		{http.MethodGet, "/platform/v1/directory/models?limit=201", "", messages.ErrorFieldInvalid},
		{http.MethodGet, "/platform/v1/directory/models?q=" + strings.Repeat("a", 129), "", messages.ErrorFieldInvalid},
		{http.MethodGet, "/platform/v1/directory/nodes", "", messages.ErrorNotFound},
	} {
		if rec := r.do(t, tc.method, tc.path, r.token, tc.body, nil); code(t, rec) != tc.code {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body)
		}
	}
	if !strings.Contains(r.logs.String(), `msg="app platform write" audit=true instance=lab instance_id=`+instID) ||
		!strings.Contains(r.logs.String(), "action=deployments.create object_id=7 result=ok") {
		t.Fatalf("audit log: %s", r.logs)
	}
}

// A member the service does not declare is refused with the member named;
// one it declares and was not granted is APP_GRANT_MISSING; each member is
// its own: the read grant does not open deployments.
func TestInferenceMembersAreEachDeclaredAndGranted(t *testing.T) {
	r, f := inferenceRig(t)
	party := r.party
	party.DeclaresPlatform = []string{appspec.PlatformRead}
	party.PlatformInference = []string{appspec.PlatformRead}
	r.parties[instID] = party
	for path, member := range map[string]string{
		"/platform/v1/deployments": appspec.PlatformDeployments, "/platform/v1/benchmarks/3": appspec.PlatformBenchmarks,
	} {
		rec := r.do(t, http.MethodGet, path, r.token, "", nil)
		var body struct {
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusForbidden || body.Code != messages.ErrorAppPlatformMemberNotPermitted || body.Params["member"] != member || body.Params["name"] != instName {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := r.do(t, http.MethodGet, "/platform/v1/directory/models", r.token, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("granted read: %d %s", rec.Code, rec.Body)
	}
	party.DeclaresPlatform = []string{appspec.PlatformRead, appspec.PlatformDeployments}
	party.Ungranted = []string{appspec.CapPlatformDeployments}
	r.parties[instID] = party
	if rec := r.do(t, http.MethodPost, "/platform/v1/deployments", r.token, `{"model_id":1}`, nil); rec.Code != http.StatusForbidden || code(t, rec) != messages.ErrorAppGrantMissing ||
		!strings.Contains(rec.Body.String(), appspec.CapPlatformDeployments) {
		t.Fatalf("not granted: %d %s", rec.Code, rec.Body)
	}
	if len(f.calls) != 1 {
		t.Fatalf("refused requests reached the inference side: %q", f.calls)
	}
	// The jobs member does not open the inference side, and the inference
	// side does not open jobs.
	party.Platform = false
	r.parties[instID] = party
	if rec := r.do(t, http.MethodGet, "/platform/v1/nodes", r.token, "", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("jobs without the jobs member: %d", rec.Code)
	}
}

// A write that forwards a valid identity records the account; an invalid
// one is refused before the inference side is reached.
func TestInferenceWritesActForTheForwardedAccount(t *testing.T) {
	r, f := inferenceRig(t)
	secret := appentry.NewIdentityKeys(master).Secret(instID)
	now := time.Now()
	user := appentry.Identity{UserID: 7, Username: "alice", Role: "admin", Instance: instName, IssuedAt: now.Add(-time.Minute).Unix(), Expires: now.Add(time.Minute).Unix()}
	header := map[string]string{appentry.OnBehalfOfHeader: appentry.SignIdentity(user, secret)}
	if rec := r.do(t, http.MethodPost, "/platform/v1/deployments", r.token, `{"model_id":12}`, header); rec.Code != http.StatusCreated ||
		f.calls[0] != "create-deployment "+instID+" "+instName+" 7" {
		t.Fatalf("on behalf: %d %s %q", rec.Code, rec.Body, f.calls)
	}
	if rec := r.do(t, http.MethodPost, "/platform/v1/benchmarks", r.token, `{"name":"b","deployment_id":7}`, header); rec.Code != http.StatusAccepted ||
		f.calls[1] != "create-benchmark "+instID+" "+instName+" 7" {
		t.Fatalf("benchmark on behalf: %d %s %q", rec.Code, rec.Body, f.calls)
	}
	other := user
	other.Instance = "someone-else"
	bad := map[string]string{appentry.OnBehalfOfHeader: appentry.SignIdentity(other, secret)}
	if rec := r.do(t, http.MethodPost, "/platform/v1/deployments", r.token, `{"model_id":12}`, bad); rec.Code != http.StatusBadRequest ||
		code(t, rec) != messages.ErrorAppOnBehalfOfInvalid || len(f.calls) != 2 {
		t.Fatalf("another instance's identity: %d %s", rec.Code, rec.Body)
	}
}

// The inference side's refusals keep their statuses: its own codes by
// table, a console route's by the status it wrote; until it is wired the
// routes answer 503.
func TestInferenceAnswersItsErrors(t *testing.T) {
	r, f := inferenceRig(t)
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{messages.NewProductError(messages.ErrorAppDeploymentNotFound, "x", nil), 404, messages.ErrorAppDeploymentNotFound},
		{messages.NewProductError(messages.ErrorAppPlatformDeploymentsLimit, "x", nil), 409, messages.ErrorAppPlatformDeploymentsLimit},
		{&consoleStatus{status: 400, err: messages.NewProductError("REPLICAS_TOO_MANY", "x", nil)}, 400, "REPLICAS_TOO_MANY"},
	} {
		f.err = tc.err
		if rec := r.do(t, http.MethodGet, "/platform/v1/deployments/7", r.token, "", nil); rec.Code != tc.status || code(t, rec) != tc.code {
			t.Fatalf("%v: %d %s", tc.err, rec.Code, rec.Body)
		}
	}
	bare := newRig(t)
	party := bare.party
	party.PlatformInference = []string{appspec.PlatformDeployments}
	bare.parties[instID] = party
	if rec := bare.do(t, http.MethodGet, "/platform/v1/deployments", bare.token, "", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired: %d %s", rec.Code, rec.Body)
	}
}

// consoleStatus is a refusal of a console route, as api.AppInferenceError.
type consoleStatus struct {
	status int
	err    *messages.ProductError
}

func (e *consoleStatus) Error() string   { return e.err.Error() }
func (e *consoleStatus) Unwrap() error   { return e.err }
func (e *consoleStatus) StatusCode() int { return e.status }
