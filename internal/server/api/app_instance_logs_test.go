package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// appsRigInstance imports the web app and creates its instance.
func appsRigInstance(t *testing.T, r *appsRig) string {
	t.Helper()
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(appsWebApp, false)); rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances", `{"app":"hello"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var inst struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &inst); err != nil {
		t.Fatal(err)
	}
	return inst.ID
}

// An instance's container logs stream over SSE through its node, the way a
// job run's do: no container on the node is 404 APP_INSTANCE_LOGS_NONE (not
// the runtime's words as a log line), a node that cannot read them 503
// APP_INSTANCE_LOGS_UNAVAILABLE, a server without node streams 503, an
// unknown instance 404 APP_INSTANCE_NOT_FOUND.
func TestAppInstanceLogs(t *testing.T) {
	r := newAppsRig(t)
	id := appsRigInstance(t, r)
	path := "/api/v1/app-instances/" + id + "/logs"
	if rec := r.do(r.session, http.MethodGet, path, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("logs without node streams: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodPost, path, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST logs: %d", rec.Code)
	}
	streams := &jobLogStreams{}
	deps := r.deps
	deps.NodeStreams = streams
	r.h = Router(deps)
	for _, tc := range []struct {
		answer proto.AppLogsAnswer
		logs   string
		status int
		body   string
	}{
		{proto.AppLogsAnswer{Code: proto.ErrorAppJobLogsNone}, "", http.StatusNotFound,
			`{"code":"APP_INSTANCE_LOGS_NONE","error":"app instance ` + id + ` has no logs: its container does not exist on its node","params":{"id":"` + id + `"}}`},
		{proto.AppLogsAnswer{Code: proto.ErrorAppJobLogsUnavailable, Message: "Cannot connect to the Docker daemon"}, "", http.StatusServiceUnavailable,
			`{"code":"APP_INSTANCE_LOGS_UNAVAILABLE","error":"the node could not read the logs of app instance ` + id + `: Cannot connect to the Docker daemon","params":{"id":"` + id + `"}}`},
		{proto.AppLogsAnswer{}, "listening on :8080\nGET /healthz 401\n", http.StatusOK, "data: listening on :8080\n\ndata: GET /healthz 401\n\n"},
	} {
		streams.answer, streams.logs = tc.answer, tc.logs
		rec := r.do(r.session, http.MethodGet, path, "")
		if rec.Code != tc.status || strings.TrimSpace(rec.Body.String()) != strings.TrimSpace(tc.body) {
			t.Errorf("answer %+v: %d %s, want %d %s", tc.answer, rec.Code, rec.Body, tc.status, tc.body)
		}
		if streams.node != r.node.UUID || streams.run != id {
			t.Errorf("opened %s on %s", streams.run, streams.node)
		}
		if tc.status == http.StatusOK && rec.Header().Get("Content-Type") != "text/event-stream" {
			t.Errorf("content type %q", rec.Header().Get("Content-Type"))
		}
	}
	for _, missing := range []string{"app-0000000000ff", "not-an-id"} {
		rec := r.do(r.session, http.MethodGet, "/api/v1/app-instances/"+missing+"/logs", "")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "APP_INSTANCE_NOT_FOUND") {
			t.Errorf("logs of %s: %d %s", missing, rec.Code, rec.Body)
		}
	}
}

// What the node reports while it waits for the health path reaches the
// instance on the wire as a step and a probe, with the server's hint; an
// APP_UNHEALTHY failure keeps the probe, a running instance has neither.
func TestAppInstanceProbeOnTheWire(t *testing.T) {
	r := newAppsRig(t)
	id := appsRigInstance(t, r)
	get := func() map[string]any {
		t.Helper()
		rec := r.do(r.session, http.MethodGet, "/api/v1/app-instances/"+id, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("get: %d %s", rec.Code, rec.Body)
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	port := get()["web_port"]
	report := func(st proto.AppStatus) {
		t.Helper()
		gen, _ := get()["generation"].(float64)
		st.ID, st.Generation = id, int64(gen)
		if err := r.st.ApplyAppStatuses([]approw.StatusReport{{NodeID: r.node.ID, Status: st}}); err != nil {
			t.Fatal(err)
		}
	}
	report(proto.AppStatus{State: proto.AppStarting, Step: proto.AppStepCreating})
	if got := get(); got["step"] != "creating_container" || got["probe"] != nil {
		t.Fatalf("creating: step %v probe %v", got["step"], got["probe"])
	}
	for _, tc := range []struct {
		seen proto.AppProbe
		want string
	}{
		{proto.AppProbe{}, `{"error":"","hint":"","path":"","port":%v,"status":0}`},
		{proto.AppProbe{Status: 401}, `{"error":"","hint":"identity","path":"","port":%v,"status":401}`},
		{proto.AppProbe{Status: 403}, `{"error":"","hint":"identity","path":"","port":%v,"status":403}`},
		{proto.AppProbe{Status: 404}, `{"error":"","hint":"base_path","path":"","port":%v,"status":404}`},
		{proto.AppProbe{Status: 500}, `{"error":"","hint":"","path":"","port":%v,"status":500}`},
		{proto.AppProbe{Error: proto.AppProbeRefused}, `{"error":"connection_refused","hint":"listen","path":"","port":%v,"status":0}`},
		{proto.AppProbe{Error: proto.AppProbeTimeout}, `{"error":"timeout","hint":"slow","path":"","port":%v,"status":0}`},
		{proto.AppProbe{Error: proto.AppProbeReset}, `{"error":"connection_reset","hint":"","path":"","port":%v,"status":0}`},
	} {
		st := proto.AppStatus{State: proto.AppStarting, Step: proto.AppStepAwaitingHealth}
		if tc.seen != (proto.AppProbe{}) {
			seen := tc.seen
			st.Probe = &seen
		}
		report(st)
		got := get()
		probe, _ := json.Marshal(got["probe"])
		if got["step"] != "awaiting_health" || string(probe) != strings.ReplaceAll(tc.want, "%v", jsonNumber(port)) {
			t.Errorf("seen %+v: step %v probe %s", tc.seen, got["step"], probe)
		}
	}
	report(proto.AppStatus{State: proto.AppFailed, Code: proto.ErrorAppUnhealthy, Probe: &proto.AppProbe{Status: 401}})
	got := get()
	if probe, _ := got["probe"].(map[string]any); got["step"] != "" || probe["status"] != float64(401) || probe["hint"] != "identity" {
		t.Fatalf("unhealthy: step %v probe %v", got["step"], got["probe"])
	}
	// A new generation clears what the node saw of the old one.
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances/"+id+"/restart", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("restart: %d", rec.Code)
	}
	if got := get(); got["probe"] != nil || got["step"] != "" || got["code"] != "" {
		t.Fatalf("after a restart: %v", got)
	}
	report(proto.AppStatus{State: proto.AppRunning})
	if got := get(); got["probe"] != nil || got["step"] != "" {
		t.Fatalf("running: %v", got)
	}
}

func jsonNumber(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
