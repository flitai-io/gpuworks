package appplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

const (
	instID   = "app-0123456789ab"
	instName = "lab"
	nodeUUID = "node-a"
	master   = "platform-test-master-secret"
)

type fakeParties map[string]apps.CallParty

func (f fakeParties) CallPartyByID(id string) (apps.CallParty, bool) {
	p, ok := f[id]
	return p, ok && p.RunID == ""
}

// RunParty is a run's party, kept under the run's ID while the run has not
// ended (a test deletes it to end the run).
func (f fakeParties) RunParty(runID, node string) (apps.CallParty, bool) {
	p, ok := f[runID]
	return p, ok && p.RunID == runID && p.NodeUUID == node
}

// fakeJobs records each call as "method instance args" and answers what
// it is told; err fails every call.
type fakeJobs struct {
	mu    sync.Mutex
	calls []string
	err   error
	user  uint
}

func (f *fakeJobs) record(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
	return f.err
}

func (f *fakeJobs) PlatformNodes(_ context.Context, id string) ([]dto.AppPlatformNode, error) {
	return []dto.AppPlatformNode{{NodeUUID: nodeUUID, GPUs: []dto.AppPlatformGPU{}, NetworkGroups: []string{}}}, f.record("nodes " + id)
}
func (f *fakeJobs) JobOptionsForModels(_ context.Context, id, job string, chosen []string) (dto.AppJobOptions, error) {
	chosenModels, err := apps.ChosenModels(chosen)
	if err != nil {
		return dto.AppJobOptions{}, err
	}
	models := ""
	for k, v := range chosenModels {
		models += " " + k + ":" + strconv.FormatUint(uint64(v), 10)
	}
	return dto.AppJobOptions{}, f.record("options " + id + " " + job + models)
}
func (f *fakeJobs) PlatformCreateJobRun(_ context.Context, id string, req dto.AppJobRunCreateRequest, user uint) (dto.AppJobRun, error) {
	f.mu.Lock()
	f.user = user
	f.mu.Unlock()
	return dto.AppJobRun{ID: "jobrun-000000000001", Group: req.Group}, f.record("create " + id + " " + req.Job)
}
func (f *fakeJobs) JobRuns(_ context.Context, id string, q dto.AppJobRunQuery) ([]dto.AppJobRun, error) {
	full := ""
	if q.FullResults {
		full = " full"
	}
	return nil, f.record("list " + id + " " + q.Group + " " + strings.Join(q.States, ",") + full)
}
func (f *fakeJobs) PlatformJobRun(_ context.Context, id, run string) (dto.AppJobRun, error) {
	return dto.AppJobRun{ID: run}, f.record("get " + id + " " + run)
}
func (f *fakeJobs) PlatformCancelJobRun(_ context.Context, id, run string) (dto.AppJobRun, error) {
	return dto.AppJobRun{ID: run}, f.record("cancel " + id + " " + run)
}
func (f *fakeJobs) PlatformDeleteJobRun(_ context.Context, id, run string) error {
	return f.record("delete " + id + " " + run)
}
func (f *fakeJobs) PlatformJobRunNodeUUID(_ context.Context, id, run string, rank int) (string, error) {
	return nodeUUID, f.record("logs " + id + " " + run)
}
func (f *fakeJobs) WaitJobRunGroup(_ context.Context, id, group, since string, wait time.Duration) (dto.AppJobRunGroup, error) {
	extra := ""
	if since != "" || wait > 0 {
		extra = " " + since + " " + wait.String()
	}
	return dto.AppJobRunGroup{Group: group}, f.record("group " + id + " " + group + extra)
}

// fakeModels records each call as fakeJobs does.
type fakeModels struct{ jobs *fakeJobs }

func (f fakeModels) PlatformRegisterModel(_ context.Context, id string, req dto.AppPlatformModelRequest) (dto.AppPlatformModel, error) {
	return dto.AppPlatformModel{ID: 9, Name: req.Name}, f.jobs.record("register-model " + id + " " + req.SourcePath + " " + req.JobRunID)
}
func (f fakeModels) PlatformModels(_ context.Context, id string) ([]dto.AppPlatformModel, error) {
	return nil, f.jobs.record("models " + id)
}
func (f fakeModels) PlatformModel(_ context.Context, id string, model uint) (dto.AppPlatformModel, error) {
	return dto.AppPlatformModel{ID: model}, f.jobs.record("model " + id + " " + strconv.FormatUint(uint64(model), 10))
}
func (f fakeModels) PlatformDeleteModel(_ context.Context, id string, model uint) error {
	return f.jobs.record("delete-model " + id + " " + strconv.FormatUint(uint64(model), 10))
}
func (f *fakeJobs) CancelJobRunGroup(_ context.Context, id, group string) (dto.AppJobRunGroupCancel, error) {
	return dto.AppJobRunGroupCancel{Canceled: []string{}}, f.record("cancel-group " + id + " " + group)
}

// fakeLogs answers a logtail stream holding lines, then silence.
type fakeLogs struct {
	lines  []string
	answer proto.AppLogsAnswer
}

func (f fakeLogs) OpenAppJobLogs(_ context.Context, _, _ string) (proto.AppLogsAnswer, net.Conn, error) {
	if f.answer.Code != "" {
		return f.answer, nil, nil
	}
	server, client := net.Pipe()
	go func() {
		for _, l := range f.lines {
			_, _ = io.WriteString(server, l+"\n")
		}
		// The container still runs: the stream stays open.
		time.Sleep(2 * time.Second)
		_ = server.Close()
	}()
	return proto.AppLogsAnswer{}, client, nil
}

type rig struct {
	h       *Handler
	jobs    *fakeJobs
	logs    *bytes.Buffer
	token   string
	party   apps.CallParty
	parties fakeParties
}

func newRig(t *testing.T) *rig {
	t.Helper()
	keys := NewKeys(master)
	party := apps.CallParty{EntryTarget: apps.EntryTarget{ID: instID, Name: instName, NodeUUID: nodeUUID, Generation: 3}, App: "suite", Platform: true}
	r := &rig{jobs: &fakeJobs{}, logs: &bytes.Buffer{}, token: keys.Token(instID, 3), party: party, parties: fakeParties{instID: party}}
	identity := appentry.NewIdentityKeys(master)
	r.h = New(Options{Parties: r.parties, Jobs: r.jobs, Models: fakeModels{r.jobs}, Logs: fakeLogs{lines: []string{"one", "two", "three"}}, Keys: keys,
		Identity: identity.Secret, Log: slog.New(slog.NewTextHandler(r.logs, nil))})
	return r
}

func (r *rig) do(t *testing.T, method, path, token, body string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.h.Serve(rec, req, apps.CallFrom{InstanceID: instID, NodeUUID: nodeUUID})
	return rec
}

func code(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Code
}

// Only the instance's own platform token of its current generation, on a
// stream from its node, is admitted: the apps token, a gateway key, an
// earlier generation's token and another node's stream are refused; an
// app that does not declare the API, or was not granted it, is refused
// with its own code.
func TestPlatformAdmitsTheInstancesOwnToken(t *testing.T) {
	r := newRig(t)
	if rec := r.do(t, http.MethodGet, "/platform/v1/nodes", r.token, "", nil); rec.Code != http.StatusOK || r.jobs.calls[0] != "nodes "+instID {
		t.Fatalf("own token: %d %s %v", rec.Code, rec.Body, r.jobs.calls)
	}
	for name, token := range map[string]string{
		"apps token":          appentry.NewCallKeys(master).Token(instID, 3),
		"earlier generation":  NewKeys(master).Token(instID, 2),
		"another server":      NewKeys("other").Token(instID, 3),
		"none":                "",
		"a gateway key":       "gw-0123456789",
		"another's instances": NewKeys(master).Token("app-ffffffffffff", 3),
	} {
		if rec := r.do(t, http.MethodGet, "/platform/v1/nodes", token, "", nil); rec.Code != http.StatusUnauthorized || code(t, rec) != messages.ErrorAppPlatformTokenInvalid {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/platform/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+r.token)
	rec := httptest.NewRecorder()
	r.h.Serve(rec, req, apps.CallFrom{InstanceID: instID, NodeUUID: "node-b"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("a stream from another node: %d", rec.Code)
	}

	undeclared := r.party
	undeclared.Platform = false
	r.parties[instID] = undeclared
	if rec := r.do(t, http.MethodGet, "/platform/v1/nodes", r.token, "", nil); rec.Code != http.StatusForbidden || code(t, rec) != messages.ErrorAppPlatformNotPermitted {
		t.Fatalf("undeclared: %d %s", rec.Code, rec.Body)
	}
	undeclared.Ungranted = []string{appspec.CapPlatformJobs}
	r.parties[instID] = undeclared
	if rec := r.do(t, http.MethodGet, "/platform/v1/nodes", r.token, "", nil); rec.Code != http.StatusForbidden || code(t, rec) != messages.ErrorAppGrantMissing {
		t.Fatalf("revoked: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(r.logs.String(), r.token) || !strings.Contains(r.logs.String(), "app platform call") {
		t.Fatalf("access log: %s", r.logs)
	}
}

// Every route reaches the service with the caller's own instance, and the
// rest is a 404 in the API's error shape.
func TestPlatformRoutesAreScopedToTheCaller(t *testing.T) {
	r := newRig(t)
	for _, tc := range []struct {
		method, path, body string
		status             int
		call               string
	}{
		{http.MethodGet, "/platform/v1/job-options?job=burn", "", 200, "options " + instID + " burn"},
		{http.MethodPost, "/platform/v1/job-runs", `{"job":"burn","group":"g1","gpus":{"rule":"all_idle"}}`, 201, "create " + instID + " burn"},
		{http.MethodGet, "/platform/v1/job-runs?group=g1&state=pending,running", "", 200, "list " + instID + " g1 pending,running"},
		{http.MethodGet, "/platform/v1/job-runs/jobrun-000000000001", "", 200, "get " + instID + " jobrun-000000000001"},
		{http.MethodPost, "/platform/v1/job-runs/jobrun-000000000001/cancel", "", 200, "cancel " + instID + " jobrun-000000000001"},
		{http.MethodDelete, "/platform/v1/job-runs/jobrun-000000000001", "", 204, "delete " + instID + " jobrun-000000000001"},
		{http.MethodGet, "/platform/v1/job-run-groups/g1", "", 200, "group " + instID + " g1"},
		{http.MethodPost, "/platform/v1/job-run-groups/g1/cancel", "", 200, "cancel-group " + instID + " g1"},
	} {
		before := len(r.jobs.calls)
		rec := r.do(t, tc.method, tc.path, r.token, tc.body, nil)
		if rec.Code != tc.status || len(r.jobs.calls) != before+1 || r.jobs.calls[before] != tc.call {
			t.Fatalf("%s %s: %d %s calls %v", tc.method, tc.path, rec.Code, rec.Body, r.jobs.calls[before:])
		}
	}
	for _, tc := range []struct{ method, path, body, code string }{
		{http.MethodGet, "/platform/v1/job-options", "", messages.ErrorFieldInvalid},
		{http.MethodGet, "/platform/v1/job-runs?state=done", "", messages.ErrorFieldInvalid},
		{http.MethodGet, "/platform/v1/job-runs?limit=0", "", messages.ErrorFieldInvalid},
		{http.MethodPost, "/platform/v1/job-runs", `{"job":"burn","extra":1}`, messages.ErrorBadRequest},
		{http.MethodPost, "/platform/v1/job-runs", `{}`, messages.ErrorFieldInvalid},
		{http.MethodGet, "/platform/v1/apps", "", messages.ErrorNotFound},
		{http.MethodPut, "/platform/v1/job-runs", "", messages.ErrorNotFound},
	} {
		if rec := r.do(t, tc.method, tc.path, r.token, tc.body, nil); code(t, rec) != tc.code {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body)
		}
	}
}

// The service's product errors keep the console's statuses; parameters
// with problems are 422 with each problem.
func TestPlatformAnswersTheServicesErrors(t *testing.T) {
	r := newRig(t)
	for _, tc := range []struct {
		code   string
		status int
	}{
		{messages.ErrorAppJobRunNotFound, 404}, {messages.ErrorAppJobGPUsInvalid, 400}, {messages.ErrorAppJobCardBusy, 409},
		{messages.ErrorAppPlatformRunsLimit, 409}, {messages.ErrorAppJobGroupNotFound, 404},
	} {
		r.jobs.err = messages.NewProductError(tc.code, "refused", nil)
		if rec := r.do(t, http.MethodGet, "/platform/v1/job-runs/jobrun-000000000001", r.token, "", nil); rec.Code != tc.status || code(t, rec) != tc.code {
			t.Fatalf("%s: %d %s", tc.code, rec.Code, rec.Body)
		}
	}
	r.jobs.err = errors.New("database is down")
	if rec := r.do(t, http.MethodGet, "/platform/v1/nodes", r.token, "", nil); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "database") {
		t.Fatalf("internal: %d %s", rec.Code, rec.Body)
	}
}

// A run created on behalf of a user records that user when the app
// forwards the identity the entry signed for it, issued no more than ten
// minutes ago; anything else is refused with the reason.
func TestPlatformOnBehalfOf(t *testing.T) {
	r := newRig(t)
	secret := appentry.NewIdentityKeys(master).Secret(instID)
	now := time.Now()
	sign := func(id appentry.Identity) string { return appentry.SignIdentity(id, secret) }
	user := appentry.Identity{UserID: 7, Username: "alice", Role: "admin", Instance: instName, IssuedAt: now.Add(-5 * time.Minute).Unix(), Expires: now.Add(-4 * time.Minute).Unix()}
	post := func(value string) *httptest.ResponseRecorder {
		return r.do(t, http.MethodPost, "/platform/v1/job-runs", r.token, `{"job":"burn"}`, map[string]string{appentry.OnBehalfOfHeader: value})
	}
	if rec := post(sign(user)); rec.Code != http.StatusCreated || r.jobs.user != 7 {
		t.Fatalf("held five minutes: %d %s user %d", rec.Code, rec.Body, r.jobs.user)
	}
	old := user
	old.IssuedAt, old.Expires = now.Add(-11*time.Minute).Unix(), now.Add(-10*time.Minute).Unix()
	other := user
	other.Instance = "someone-else"
	app := appentry.Identity{Subject: appentry.SubjectApp, App: "x", From: "y", Instance: instName, IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}
	for _, tc := range []struct{ name, value, reason string }{
		{"stale", sign(old), "expired"},
		{"another instance's", sign(other), "instance"},
		{"an app's call", sign(app), "subject"},
		{"forged", appentry.SignIdentity(user, "not-the-secret"), "signature"},
		{"garbage", "x.y", "signature"},
	} {
		rec := post(tc.value)
		var body struct {
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusBadRequest || body.Code != messages.ErrorAppOnBehalfOfInvalid || body.Params["reason"] != tc.reason {
			t.Fatalf("%s: %d %s", tc.name, rec.Code, rec.Body)
		}
	}
	r.jobs.user = 99
	if rec := r.do(t, http.MethodPost, "/platform/v1/job-runs", r.token, `{"job":"burn"}`, nil); rec.Code != http.StatusCreated || r.jobs.user != 0 {
		t.Fatalf("no user: %d user %d", rec.Code, r.jobs.user)
	}
}

// One instance calling too fast is answered 429 with Retry-After; the
// bucket refills.
func TestPlatformBoundsTheRate(t *testing.T) {
	r := newRig(t)
	now := time.Unix(1_800_000_000, 0)
	r.h.now = func() time.Time { return now }
	for i := 0; i < RequestBurst; i++ {
		if rec := r.do(t, http.MethodGet, "/platform/v1/nodes", r.token, "", nil); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, rec.Code)
		}
	}
	rec := r.do(t, http.MethodGet, "/platform/v1/nodes", r.token, "", nil)
	if rec.Code != http.StatusTooManyRequests || code(t, rec) != messages.ErrorAppPlatformBusy || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("over the burst: %d %s", rec.Code, rec.Body)
	}
	now = now.Add(time.Second)
	if rec := r.do(t, http.MethodGet, "/platform/v1/nodes", r.token, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("after a second: %d", rec.Code)
	}
}

// A log tail is what the stream holds now, the last lines asked for, as
// plain text, without waiting for a running container to exit; a run
// without a container is 404.
func TestPlatformLogTail(t *testing.T) {
	r := newRig(t)
	started := time.Now()
	rec := r.do(t, http.MethodGet, "/platform/v1/job-runs/jobrun-000000000001/logs?tail=2", r.token, "", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "two\nthree\n" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("tail: %d %q", rec.Code, rec.Body)
	}
	if time.Since(started) > 1900*time.Millisecond {
		t.Fatalf("the tail waited for the stream to end: %v", time.Since(started))
	}
	r.h.logs = fakeLogs{answer: proto.AppLogsAnswer{Code: proto.ErrorAppJobLogsNone}}
	if rec := r.do(t, http.MethodGet, "/platform/v1/job-runs/jobrun-000000000001/logs", r.token, "", nil); rec.Code != http.StatusNotFound || code(t, rec) != proto.ErrorAppJobLogsNone {
		t.Fatalf("no container: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(t, http.MethodGet, "/platform/v1/job-runs/jobrun-000000000001/logs?tail=500", r.token, "", nil); code(t, rec) != messages.ErrorFieldInvalid {
		t.Fatalf("tail over the bound: %d %s", rec.Code, rec.Body)
	}
}
