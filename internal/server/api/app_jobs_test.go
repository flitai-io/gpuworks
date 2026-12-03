package api

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// appsJobApp is an app with only a job: two cards at least, typed
// parameters, no data.
const appsJobApp = `name: soak
x-gpuworks:
  schema: 2
  title: {en: Soak, zh: 浸泡}
  description: {en: A job, zh: 一个任务}
services:
  soak:
    image: example/soak:1
    profiles: [job]
    command: ["soak", "--seconds", "${SECONDS:-60}"]
    environment:
      MODE: ${MODE:-fast}
      TAG: ${TAG}
    x-gpuworks:
      job:
        title: {en: Soak, zh: 浸泡}
        gpus: {min: 2}
        params:
          - name: SECONDS
            type: int
            default: 60
            min: 10
            required: true
          - name: MODE
            type: enum
            default: fast
            options: [fast, slow]
          - name: TAG
            type: string
`

// jobsRig is the apps rig with the soak app installed, an instance of it and
// three cards on the node.
func jobsRig(t *testing.T) (*appsRig, string) {
	t.Helper()
	r := newAppsRig(t)
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(appsJobApp, false)); rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances", `{"app":"soak"}`)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"state":"jobs_only"`) || !strings.Contains(rec.Body.String(), `"web_port":0`) {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var inst struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &inst)
	for i := 0; i < 3; i++ {
		card := store.GPU{NodeID: r.node.ID, Index: i, Ident: "GPU-" + string(rune('a'+i)), Name: "L40S", MemoryTotal: 48 << 30}
		if err := r.st.DB().Create(&card).Error; err != nil {
			t.Fatal(err)
		}
	}
	return r, inst.ID
}

// Every job run route is for administrators.
func TestAppJobRoutesNeedAnAdministrator(t *testing.T) {
	r := newAppsRig(t)
	for _, route := range [][2]string{
		{http.MethodGet, "/api/v1/app-instances/app-0123456789ab/job-options?job=x"},
		{http.MethodGet, "/api/v1/app-instances/app-0123456789ab/job-runs"},
		{http.MethodPost, "/api/v1/app-instances/app-0123456789ab/job-runs"},
		{http.MethodGet, "/api/v1/app-job-runs/jobrun-0123456789ab"},
		{http.MethodPost, "/api/v1/app-job-runs/jobrun-0123456789ab/cancel"},
		{http.MethodDelete, "/api/v1/app-job-runs/jobrun-0123456789ab"},
		{http.MethodGet, "/api/v1/app-job-runs/jobrun-0123456789ab/logs"},
	} {
		if rec := r.do("", route[0], route[1], ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: %d", route[0], route[1], rec.Code)
		}
		if rec := r.do(r.viewer, route[0], route[1], ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ErrorAdministratorRequired) {
			t.Errorf("%s %s as a viewer: %d %s", route[0], route[1], rec.Code, rec.Body)
		}
	}
}

// The form's options on the wire: the job's parameters as the catalog lists
// them, the node with its idle cards.
func TestAppJobOptionsWire(t *testing.T) {
	r, id := jobsRig(t)
	rec := r.do(r.session, http.MethodGet, "/api/v1/app-instances/"+id+"/job-options?job=soak", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("options: %d %s", rec.Code, rec.Body)
	}
	want := `{"job":{"name":"soak","title":{"en":"Soak","zh":"浸泡"},"description":{"en":"","zh":""},"gpus":2,"gpu_vendors":[],"gpu_min_memory_gib":0,"privileged":false,"params":[` +
		`{"name":"SECONDS","type":"int","default":"60","required":true,"title":{"en":"","zh":""},"description":{"en":"","zh":""},"min":10,"max":null,"options":[]},` +
		`{"name":"MODE","type":"enum","default":"fast","required":false,"title":{"en":"","zh":""},"description":{"en":"","zh":""},"min":null,"max":null,"options":["fast","slow"]},` +
		`{"name":"TAG","type":"string","default":null,"required":false,"title":{"en":"","zh":""},"description":{"en":"","zh":""},"min":null,"max":null,"options":[]}],` +
		`"cancel_grace_seconds":30,"rdma":false,"gateway":false,"calls":false,"platform":[]},` +
		`"gpus_min":2,"gpus_optional":false,"gpus_default":"all_idle","nodes_min":1,"nodes_max":1,"network_groups":[],` +
		`"nodes":[{"node_uuid":"` + r.node.UUID + `","node_name":"apps-host","eligible":true,"reason":"","cards":[` +
		`{"index":0,"name":"L40S","memory_bytes":51539607552,"eligible":true,"reason":""},{"index":1,"name":"L40S","memory_bytes":51539607552,"eligible":true,"reason":""},` +
		`{"index":2,"name":"L40S","memory_bytes":51539607552,"eligible":true,"reason":""}],` +
		`"multi_node_reason":"","network_groups":[],"missing_models":[],"wait_eligible":true}],"model_params":[],` +
		`"wait":{"max_timeout_seconds":86400,"default_timeout_seconds":3600,"max_per_instance":32,"max_platform":1000,"waiting_instance":0,"waiting_platform":0,"full":[]},` +
		`"cancel_grace_seconds":30}` + "\n"
	if rec.Body.String() != want {
		t.Fatalf("options =\n%s\nwant\n%s", rec.Body, want)
	}
	for _, tc := range []struct {
		path   string
		status int
		code   string
	}{
		{"/api/v1/app-instances/" + id + "/job-options", http.StatusBadRequest, "FIELD_INVALID"},
		{"/api/v1/app-instances/" + id + "/job-options?job=nope", http.StatusNotFound, "APP_JOB_NOT_FOUND"},
		{"/api/v1/app-instances/app-0000000000ff/job-options?job=soak", http.StatusNotFound, "APP_INSTANCE_NOT_FOUND"},
	} {
		if rec := r.do(r.session, http.MethodGet, tc.path, ""); rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.code) {
			t.Errorf("%s: %d %s, want %d %s", tc.path, rec.Code, rec.Body, tc.status, tc.code)
		}
	}
}

// Starting a run through the route: the parameters checked field by field
// with their codes, the cards and the node, then 201 with the run as the wire
// spells it; a second run on the same cards is 409 with the card and why.
func TestCreateAppJobRunWire(t *testing.T) {
	r, id := jobsRig(t)
	path := "/api/v1/app-instances/" + id + "/job-runs"
	for _, tc := range []struct {
		body     string
		status   int
		code     string
		problems map[string]string
	}{
		{`{}`, http.StatusBadRequest, "FIELD_INVALID", nil},
		{`{"job":"soak","extra":1}`, http.StatusBadRequest, "", nil},
		{`{"job":"nope","gpu_indexes":[0,1]}`, http.StatusNotFound, "APP_JOB_NOT_FOUND", nil},
		{`{"job":"soak","params":{"SECONDS":"5","MODE":"medium","SPEED":"1"},"gpu_indexes":[0,1]}`, http.StatusUnprocessableEntity, "APP_JOB_PARAMS_INVALID",
			map[string]string{"params.SECONDS": "APP_PARAM_VALUE_RANGE", "params.MODE": "APP_PARAM_VALUE_OPTION", "params.SPEED": "APP_PARAM_UNKNOWN"}},
		{`{"job":"soak","params":{"SECONDS":""},"gpu_indexes":[0,1]}`, http.StatusUnprocessableEntity, "APP_JOB_PARAMS_INVALID",
			map[string]string{"params.SECONDS": "APP_PARAM_REQUIRED"}},
		{`{"job":"soak","gpu_indexes":[0]}`, http.StatusBadRequest, "APP_JOB_GPUS_INVALID", nil},
		{`{"job":"soak","gpu_indexes":[0,0]}`, http.StatusBadRequest, "APP_JOB_GPUS_INVALID", nil},
		{`{"job":"soak","node_uuid":"elsewhere","gpu_indexes":[0,1]}`, http.StatusConflict, "APP_JOB_NODE_INELIGIBLE", nil},
		{`{"job":"soak","gpu_indexes":[0,7]}`, http.StatusConflict, "APP_JOB_CARD_BUSY", nil},
		// The job runs on one node: ranks are checked against that.
		{`{"job":"soak","ranks":[{"node_uuid":"a","gpu_indexes":[0,1]},{"node_uuid":"b","gpu_indexes":[0,1]}]}`, http.StatusBadRequest, "APP_JOB_RANKS_INVALID", nil},
		{`{"job":"soak","node_uuid":"a","ranks":[{"node_uuid":"a","gpu_indexes":[0,1]}]}`, http.StatusBadRequest, "APP_JOB_RANKS_INVALID", nil},
		{`{"job":"soak","ranks":[{"node_uuid":"a","gpu_indexes":[0]}]}`, http.StatusBadRequest, "APP_JOB_GPUS_INVALID", nil},
	} {
		rec := r.do(r.session, http.MethodPost, path, tc.body)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.code) {
			t.Fatalf("%s: %d %s, want %d %s", tc.body, rec.Code, rec.Body, tc.status, tc.code)
		}
		if tc.problems == nil {
			continue
		}
		var refused struct {
			Code     string           `json:"code"`
			Problems []dto.AppProblem `json:"problems"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &refused); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, p := range refused.Problems {
			got[p.Path] = p.Code
		}
		if !reflect.DeepEqual(got, tc.problems) {
			t.Fatalf("%s: problems %v, want %v", tc.body, got, tc.problems)
		}
	}

	rec := r.do(r.session, http.MethodPost, path, `{"job":"soak","params":{"SECONDS":"30","TAG":"nightly"},"node_uuid":"`+r.node.UUID+`","gpu_indexes":[2,0]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var run map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(run))
	for k := range run {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "app,cancel_grace_seconds,cancelable,content_digest,created_at,created_by,created_via,deletable,exit_code,failure,finished_at,gpu_count,gpu_indexes,group,id,image,instance_id,job,models,node_name,node_uuid,params,progress,progress_detail,ranks,result,result_url,result_warnings,started_at,state,updated_at,wait_deadline,wait_reason,waiting_since" {
		t.Fatalf("run keys = %v", keys)
	}
	for key, want := range map[string]any{
		"instance_id": id, "app": "soak", "job": "soak", "state": "pending", "exit_code": nil, "failure": nil,
		"progress": float64(0), "node_uuid": r.node.UUID, "node_name": "apps-host", "gpu_count": float64(2),
		"image": "example/soak:1", "cancelable": true, "deletable": false, "started_at": nil, "finished_at": nil,
	} {
		if run[key] != want {
			t.Errorf("run.%s = %#v, want %#v", key, run[key], want)
		}
	}
	wantRanks := []any{map[string]any{"rank": float64(0), "node_uuid": r.node.UUID, "node_name": "apps-host", "gpu_indexes": []any{float64(0), float64(2)},
		"state": "pending", "exit_code": nil, "failure": nil, "result": nil, "progress_detail": nil}}
	if !reflect.DeepEqual(run["ranks"], wantRanks) {
		t.Fatalf("run.ranks = %#v", run["ranks"])
	}
	if !reflect.DeepEqual(run["params"], map[string]any{"SECONDS": "30", "MODE": "fast", "TAG": "nightly"}) ||
		!reflect.DeepEqual(run["gpu_indexes"], []any{float64(0), float64(2)}) || len(run["content_digest"].(string)) != 64 {
		t.Fatalf("run = %s", rec.Body)
	}
	runID := run["id"].(string)

	rec = r.do(r.session, http.MethodPost, path, `{"job":"soak","gpu_indexes":[1,2]}`)
	var busy struct {
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	}
	if rec.Code != http.StatusConflict || json.Unmarshal(rec.Body.Bytes(), &busy) != nil || busy.Code != "APP_JOB_CARD_BUSY" ||
		busy.Params["gpu_index"] != float64(2) || busy.Params["reason"] != "job" || busy.Params["node"] != "apps-host" {
		t.Fatalf("a second run on a held card: %d %s", rec.Code, rec.Body)
	}

	// The list, newest first, bounded; one run; cancel; delete.
	rec = r.do(r.session, http.MethodGet, path+"?limit=10", "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `{"items":[{"id":"`+runID+`"`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{"?limit=0", "?limit=201", "?limit=x"} {
		if rec := r.do(r.session, http.MethodGet, path+bad, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("list %s: %d", bad, rec.Code)
		}
	}
	if rec := r.do(r.session, http.MethodGet, path+"?before=jobrun-0000000000ff", ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "APP_JOB_RUN_NOT_FOUND") {
		t.Errorf("list after a missing run: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-job-runs/"+runID, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"`+runID+`"`) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodDelete, "/api/v1/app-job-runs/"+runID, ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "APP_JOB_RUN_ACTIVE") {
		t.Fatalf("delete an active run: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodDelete, "/api/v1/app-instances/"+id, ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "APP_INSTANCE_HAS_ACTIVE_RUNS") {
		t.Fatalf("delete the instance: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 2; i++ {
		rec = r.do(r.session, http.MethodPost, "/api/v1/app-job-runs/"+runID+"/cancel", "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"canceling"`) || !strings.Contains(rec.Body.String(), `"cancelable":false`) {
			t.Fatalf("cancel %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	for _, route := range [][2]string{
		{http.MethodGet, "/api/v1/app-job-runs/jobrun-0000000000ff"},
		{http.MethodPost, "/api/v1/app-job-runs/jobrun-0000000000ff/cancel"},
		{http.MethodDelete, "/api/v1/app-job-runs/jobrun-0000000000ff"},
		{http.MethodGet, "/api/v1/app-job-runs/not-a-run/logs"},
	} {
		if rec := r.do(r.session, route[0], route[1], ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "APP_JOB_RUN_NOT_FOUND") {
			t.Errorf("%s %s: %d %s", route[0], route[1], rec.Code, rec.Body)
		}
	}
	if rec := r.do(r.session, http.MethodPut, "/api/v1/app-job-runs/"+runID, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT a run: %d", rec.Code)
	}
	// Logs need the node's stream; this server has none. A rank the run
	// does not have, or that is not a rank, is refused first.
	for _, rank := range []string{"", "?rank=0"} {
		if rec := r.do(r.session, http.MethodGet, "/api/v1/app-job-runs/"+runID+"/logs"+rank, ""); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("logs%s without streams: %d %s", rank, rec.Code, rec.Body)
		}
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-job-runs/"+runID+"/logs?rank=1", ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "APP_JOB_RANK_NOT_FOUND") {
		t.Errorf("logs of rank 1: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{"?rank=x", "?rank=-1"} {
		if rec := r.do(r.session, http.MethodGet, "/api/v1/app-job-runs/"+runID+"/logs"+bad, ""); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "FIELD_INVALID") {
			t.Errorf("logs%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
	testAppJobRunLogsAnswers(t, r, runID)
}

// testAppJobRunLogsAnswers serves the logs of runID through node streams
// that answer as the agent does: a container that does not exist is 404
// APP_JOB_LOGS_NONE, never the runtime's words as a log line; a node that
// cannot read them 503 APP_JOB_LOGS_UNAVAILABLE; logs that follow are one
// SSE event per line.
func testAppJobRunLogsAnswers(t *testing.T, r *appsRig, runID string) {
	t.Helper()
	streams := &jobLogStreams{}
	deps := r.deps
	deps.NodeStreams = streams
	r.h = Router(deps)
	path := "/api/v1/app-job-runs/" + runID + "/logs"
	for _, tc := range []struct {
		answer proto.AppLogsAnswer
		logs   string
		status int
		body   string
	}{
		{proto.AppLogsAnswer{Code: proto.ErrorAppJobLogsNone}, "", http.StatusNotFound,
			`{"code":"APP_JOB_LOGS_NONE","error":"rank 0 of job run ` + runID + ` has no logs: its container does not exist on the node","params":{"id":"` + runID + `","rank":0}}`},
		{proto.AppLogsAnswer{Code: proto.ErrorAppJobLogsUnavailable, Message: "Cannot connect to the Docker daemon"}, "", http.StatusServiceUnavailable,
			`{"code":"APP_JOB_LOGS_UNAVAILABLE","error":"the node could not read the logs of rank 0 of job run ` + runID + `: Cannot connect to the Docker daemon","params":{"id":"` + runID + `","rank":0}}`},
		{proto.AppLogsAnswer{}, "burn: 1\nburn: 2\n", http.StatusOK, "data: burn: 1\n\ndata: burn: 2\n\n"},
	} {
		streams.answer, streams.logs = tc.answer, tc.logs
		rec := r.do(r.session, http.MethodGet, path, "")
		if rec.Code != tc.status || strings.TrimSpace(rec.Body.String()) != strings.TrimSpace(tc.body) {
			t.Errorf("answer %+v: %d %s, want %d %s", tc.answer, rec.Code, rec.Body, tc.status, tc.body)
		}
		if streams.node != r.node.UUID || streams.run != runID {
			t.Errorf("opened %s on %s", streams.run, streams.node)
		}
	}
}

// jobLogStreams answers a job run's logs as the hub does once it read the
// agent's answer: a coded answer with no stream, or the logs.
type jobLogStreams struct {
	fakeStorageStreams
	answer    proto.AppLogsAnswer
	logs      string
	node, run string
}

func (s *jobLogStreams) OpenAppJobLogs(_ context.Context, node, run string) (proto.AppLogsAnswer, net.Conn, error) {
	s.node, s.run = node, run
	if s.answer.Code != "" {
		return s.answer, nil, nil
	}
	server, client := net.Pipe()
	go func() {
		_, _ = io.WriteString(server, s.logs)
		_ = server.Close()
	}()
	return s.answer, client, nil
}

// The run on the wire, literally: every key, null where nothing is known.
func TestAppJobRunDTOWire(t *testing.T) {
	created := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	finished := created.Add(time.Minute)
	code, canceled := 3, 143
	run := dto.AppJobRun{
		ID: "jobrun-0123456789ab", InstanceID: "app-0123456789ab", App: "soak", Job: "soak", State: "failed",
		ExitCode: &code, Failure: &dto.AppJobRunFailure{Code: "APP_JOB_EXITED", Params: map[string]string{"exit_code": "3", "rank": "1"}, Message: "the job exited with code 3"},
		NodeUUID: "n1", NodeName: "gpu-1", GPUCount: 1, GPUIndexes: []int{0}, Params: map[string]string{"SECONDS": "30"},
		Image: "example/soak:1", ContentDigest: "ab", Deletable: true,
		CreatedAt: created, StartedAt: &created, FinishedAt: &finished, UpdatedAt: finished,
		Ranks: []dto.AppJobRunRank{
			{Rank: 0, NodeUUID: "n1", NodeName: "gpu-1", GPUIndexes: []int{0}, State: "canceled", ExitCode: &canceled},
			{Rank: 1, NodeUUID: "n2", NodeName: "gpu-2", GPUIndexes: []int{0}, State: "failed", ExitCode: &code,
				Failure: &dto.AppJobRunFailure{Code: "APP_JOB_EXITED", Params: map[string]string{"exit_code": "3"}, Message: "the job exited with code 3"}},
		},
		ResultURL:  "/apps/open/soak-lab/run?id=jobrun-0123456789ab",
		CreatedVia: "app", CreatedBy: &dto.AppJobRunUser{ID: 7, Username: "alice"}, Group: "suite-1",
		ResultWarnings:     []dto.AppJobRunFailure{},
		CancelGraceSeconds: 30, Models: []dto.AppJobRunModel{},
	}
	const wire = `{"id":"jobrun-0123456789ab","instance_id":"app-0123456789ab","app":"soak","job":"soak","state":"failed","exit_code":3,` +
		`"failure":{"code":"APP_JOB_EXITED","params":{"exit_code":"3","rank":"1"},"message":"the job exited with code 3"},"progress":0,` +
		`"node_uuid":"n1","node_name":"gpu-1","gpu_count":1,"gpu_indexes":[0],"params":{"SECONDS":"30"},"image":"example/soak:1","content_digest":"ab",` +
		`"cancelable":false,"deletable":true,"created_at":"2026-12-01T08:00:00Z","started_at":"2026-12-01T08:00:00Z","finished_at":"2026-12-01T08:01:00Z","updated_at":"2026-12-01T08:01:00Z",` +
		`"ranks":[{"rank":0,"node_uuid":"n1","node_name":"gpu-1","gpu_indexes":[0],"state":"canceled","exit_code":143,"failure":null,"result":null,"progress_detail":null},` +
		`{"rank":1,"node_uuid":"n2","node_name":"gpu-2","gpu_indexes":[0],"state":"failed","exit_code":3,` +
		`"failure":{"code":"APP_JOB_EXITED","params":{"exit_code":"3"},"message":"the job exited with code 3"},"result":null,"progress_detail":null}],` +
		`"result_url":"/apps/open/soak-lab/run?id=jobrun-0123456789ab","created_via":"app","created_by":{"id":7,"username":"alice"},` +
		`"group":"suite-1","result":null,"result_warnings":[],"waiting_since":null,"wait_deadline":null,"wait_reason":null,` +
		`"progress_detail":null,"cancel_grace_seconds":30,"models":[]}`
	raw, err := json.Marshal(run)
	if err != nil || string(raw) != wire {
		t.Fatalf("wire = %s %v", raw, err)
	}
	var back dto.AppJobRun
	if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back, run) {
		t.Fatalf("round trip = %+v %v", back, err)
	}
	pending, _ := json.Marshal(dto.AppJobRun{GPUIndexes: []int{}, Params: map[string]string{}})
	if !strings.Contains(string(pending), `"exit_code":null,"failure":null`) || !strings.Contains(string(pending), `"started_at":null,"finished_at":null`) {
		t.Fatalf("pending wire = %s", pending)
	}
	var req dto.AppJobRunCreateRequest
	if err := json.Unmarshal([]byte(`{"job":"soak","params":{"SECONDS":"30"},"node_uuid":"n1","gpu_indexes":[1,0]}`), &req); err != nil ||
		!reflect.DeepEqual(req, dto.AppJobRunCreateRequest{Job: "soak", Params: map[string]string{"SECONDS": "30"}, NodeUUID: "n1", GPUIndexes: []int{1, 0}}) {
		t.Fatalf("request = %+v %v", req, err)
	}
	req = dto.AppJobRunCreateRequest{}
	if err := json.Unmarshal([]byte(`{"job":"soak","ranks":[{"node_uuid":"n1","gpu_indexes":[0]},{"node_uuid":"n2","gpu_indexes":[1]}]}`), &req); err != nil ||
		!reflect.DeepEqual(req, dto.AppJobRunCreateRequest{Job: "soak", Ranks: []dto.AppJobRankPlacement{{NodeUUID: "n1", GPUIndexes: []int{0}}, {NodeUUID: "n2", GPUIndexes: []int{1}}}}) {
		t.Fatalf("ranked request = %+v %v", req, err)
	}
	req = dto.AppJobRunCreateRequest{}
	if err := json.Unmarshal([]byte(`{"job":"soak","gpus":{"rule":"count","count":1},"wait":{"timeout_seconds":600}}`), &req); err != nil || req.Wait == nil || req.Wait.TimeoutSeconds != 600 {
		t.Fatalf("a request with a wait = %+v %v", req, err)
	}
	if raw, _ := json.Marshal(dto.AppJobRunCreateRequest{Job: "soak"}); strings.Contains(string(raw), "ranks") || strings.Contains(string(raw), "wait") {
		t.Fatalf("a request without ranks says ranks: %s", raw)
	}
	opts, _ := json.Marshal(dto.AppJobOptions{Job: dto.AppJob{Params: []dto.AppJobParam{}}, GPUsOptional: true, GPUsDefault: dto.AppJobGPUsDefaultNone, NodesMin: 1, NodesMax: 8,
		NetworkGroups: []dto.AppJobNetworkGroup{{Key: "network-7", NetworkName: "roce", NetworkType: "host_rdma"}},
		Nodes: []dto.AppJobNodeOption{{NodeUUID: "n1", NodeName: "gpu-1", Reason: "model", Eligible: false, Cards: []dto.AppJobCard{}, MultiNodeReason: "vendor",
			NetworkGroups: []string{"network-7"}, MissingModels: []string{"BASE"}}},
		ModelParams: []dto.AppJobModelParam{{Param: "BASE", Required: true, Models: []dto.AppJobModelRef{{ID: 7, Name: "qwen", SourceID: "Qwen/Qwen3-0.6B"}, {ID: 8, Name: "mine"}}}},
		Wait:        dto.AppJobWaitLimits{MaxTimeoutSeconds: 86400, DefaultTimeoutSeconds: 3600, MaxPerInstance: 32, MaxPlatform: 1000, WaitingInstance: 1, WaitingPlatform: 4, Full: []string{}}, CancelGraceSeconds: 120})
	if !strings.Contains(string(opts), `"gpus_min":0,"gpus_optional":true,"gpus_default":"none","nodes_min":1,"nodes_max":8,"network_groups":[{"key":"network-7","network_name":"roce","network_type":"host_rdma"}],`+
		`"nodes":[{"node_uuid":"n1","node_name":"gpu-1","eligible":false,"reason":"model","cards":[],"multi_node_reason":"vendor","network_groups":["network-7"],"missing_models":["BASE"],"wait_eligible":false}],`+
		`"model_params":[{"param":"BASE","required":true,"title":{"en":"","zh":""},"models":[{"id":7,"name":"qwen","source_id":"Qwen/Qwen3-0.6B"},{"id":8,"name":"mine","source_id":""}]}],`+
		`"wait":{"max_timeout_seconds":86400,"default_timeout_seconds":3600,"max_per_instance":32,"max_platform":1000,"waiting_instance":1,"waiting_platform":4,"full":[]},"cancel_grace_seconds":120}`) {
		t.Fatalf("options wire = %s", opts)
	}
}

// The app write routes that read a body read it by the request body rules:
// a key no request declares is refused by its name, as
// TestNoWriteRouteTakesABodyKeyItDoesNotDeclare asks of every write route
// (its fixture has no apps service, so it lists these as refused first).
func TestAppWriteRoutesRefuseAnUndeclaredBodyKey(t *testing.T) {
	r, id := jobsRig(t)
	for _, path := range []string{"/api/v1/app-catalog", "/api/v1/app-instances", "/api/v1/app-instances/" + id + "/job-runs",
		"/api/v1/app-catalog/install", "/api/v1/app-catalog/burn/rollback", "/api/v1/app-repositories"} {
		rec := r.do(r.session, http.MethodPost, path, `{"gwks_unknown_probe":1}`)
		var answer struct {
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &answer)
		if rec.Code != http.StatusBadRequest || answer.Code != "REQUEST_FIELD_UNKNOWN" || answer.Params["field"] != "gwks_unknown_probe" {
			t.Errorf("POST %s = %d %s, want 400 REQUEST_FIELD_UNKNOWN naming gwks_unknown_probe", path, rec.Code, rec.Body)
		}
	}
}
