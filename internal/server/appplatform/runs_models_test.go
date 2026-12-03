package appplatform

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

const runID = "jobrun-00000000abcd"

// doRun is a request a job run's endpoint carried, from node.
func (r *rig) doRun(t *testing.T, method, path, token, body, node string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.h.Serve(rec, req, apps.CallFrom{NodeUUID: node, RunID: runID})
	return rec
}

// A job run's endpoint is admitted with the run's own platform token only,
// acts as the run's instance, stops working when the run ends, and reaches
// only the members its job declares and its app was granted.
func TestPlatformAdmitsAJobRunsToken(t *testing.T) {
	r := newRig(t)
	keys := NewKeys(master)
	party := r.party
	party.RunID, party.DeclaresPlatform = runID, []string{appspec.PlatformJobs}
	r.parties[runID] = party
	if rec := r.doRun(t, http.MethodGet, "/platform/v1/nodes", keys.RunToken(runID), "", nodeUUID); rec.Code != http.StatusOK || r.jobs.calls[0] != "nodes "+instID {
		t.Fatalf("run token: %d %s %v", rec.Code, rec.Body, r.jobs.calls)
	}
	for name, token := range map[string]string{
		"the instance's token": r.token,
		"another run's":        keys.RunToken("jobrun-00000000ffff"),
		"its gateway key":      keys.RunGatewayKey(runID),
		"another server's":     NewKeys("other").RunToken(runID),
	} {
		if rec := r.doRun(t, http.MethodGet, "/platform/v1/nodes", token, "", nodeUUID); rec.Code != http.StatusUnauthorized || code(t, rec) != messages.ErrorAppPlatformTokenInvalid {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := r.doRun(t, http.MethodGet, "/platform/v1/nodes", keys.RunToken(runID), "", "node-b"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a node with no rank of the run: %d", rec.Code)
	}
	// The job declares jobs, not models.
	if rec := r.doRun(t, http.MethodGet, "/platform/v1/models?mine=true", keys.RunToken(runID), "", nodeUUID); rec.Code != http.StatusForbidden ||
		code(t, rec) != messages.ErrorAppPlatformModelsNotPermitted {
		t.Fatalf("models undeclared: %d %s", rec.Code, rec.Body)
	}
	party.DeclaresPlatform = []string{appspec.PlatformJobs, appspec.PlatformModels}
	r.parties[runID] = party
	if rec := r.doRun(t, http.MethodGet, "/platform/v1/models", keys.RunToken(runID), "", nodeUUID); rec.Code != http.StatusForbidden || code(t, rec) != messages.ErrorAppGrantMissing {
		t.Fatalf("models ungranted: %d %s", rec.Code, rec.Body)
	}
	party.PlatformModels = true
	r.parties[runID] = party
	if rec := r.doRun(t, http.MethodGet, "/platform/v1/models?mine=true", keys.RunToken(runID), "", nodeUUID); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("models: %d %s", rec.Code, rec.Body)
	}
	// The run ended: its party is gone, and so is its token.
	delete(r.parties, runID)
	if rec := r.doRun(t, http.MethodGet, "/platform/v1/nodes", keys.RunToken(runID), "", nodeUUID); rec.Code != http.StatusUnauthorized {
		t.Fatalf("after the run: %d %s", rec.Code, rec.Body)
	}
}

// The models routes go to the instance's own models; include=result asks
// for full results; the group's long poll takes its bounds; a model choice
// reaches the job options.
func TestPlatformModelsAndListingOptions(t *testing.T) {
	r := newRig(t)
	r.party.PlatformModels = true
	r.parties[instID] = r.party
	body := `{"name":"tuned","source_path":"out/run-1","job_run_id":"jobrun-000000000001"}`
	if rec := r.do(t, http.MethodPost, "/platform/v1/models", r.token, body, nil); rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"name":"tuned"`) {
		t.Fatalf("register: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(t, http.MethodPost, "/platform/v1/models", r.token, `{"name":"x","path":"y"}`, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown key: %d", rec.Code)
	}
	if rec := r.do(t, http.MethodDelete, "/platform/v1/models/9", r.token, "", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(t, http.MethodDelete, "/platform/v1/models/x", r.token, "", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete a bad id: %d", rec.Code)
	}
	if rec := r.do(t, http.MethodGet, "/platform/v1/job-runs?include=result", r.token, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("include=result: %d", rec.Code)
	}
	if rec := r.do(t, http.MethodGet, "/platform/v1/job-runs?include=params", r.token, "", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("include=params: %d", rec.Code)
	}
	if rec := r.do(t, http.MethodGet, "/platform/v1/job-run-groups/g?since=abc&wait_seconds=30", r.token, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("long poll: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{"0", "61", "x"} {
		if rec := r.do(t, http.MethodGet, "/platform/v1/job-run-groups/g?since=abc&wait_seconds="+bad, r.token, "", nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("wait_seconds=%s: %d", bad, rec.Code)
		}
	}
	if rec := r.do(t, http.MethodGet, "/platform/v1/job-options?job=train&model=BASE:7", r.token, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("options with a model: %d", rec.Code)
	}
	if rec := r.do(t, http.MethodGet, "/platform/v1/job-options?job=train&model=BASE", r.token, "", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("options with a bad model: %d", rec.Code)
	}
	want := []string{
		"register-model " + instID + " out/run-1 jobrun-000000000001",
		"delete-model " + instID + " 9",
		"list " + instID + "   full",
		"group " + instID + " g abc 30s",
		"options " + instID + " train BASE:7",
	}
	if strings.Join(r.jobs.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls =\n%v\nwant\n%v", r.jobs.calls, want)
	}
}
