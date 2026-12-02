package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// gatewayApp declares a risky capability (gateway) besides its web
// interface.
const gatewayApp = `name: chat
x-gpuworks:
  schema: 2
  title: {en: Chat, zh: 对话}
  description: {en: Chats, zh: 对话}
services:
  web:
    image: example/chat:1
    command: ["chat", "--port", "${GPUWORKS_WEB_PORT:-8080}", "--key", "${GPUWORKS_GATEWAY_KEY:-}"]
    x-gpuworks:
      web: {}
      gateway: true
`

func grantErrorBody(t *testing.T, body []byte) (string, map[string]any, []string) {
	t.Helper()
	var out struct {
		Code    string         `json:"code"`
		Params  map[string]any `json:"params"`
		Missing []string       `json:"missing"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("error body %s: %v", body, err)
	}
	return out.Code, out.Params, out.Missing
}

// An import grants exactly what the request names: a missing grant is 409
// with each one under "missing", a name that is no capability 400, and the
// retired trusted key is refused as a key the request does not declare.
// The preview answers what an import would do and changes nothing.
func TestImportGrantsAndPreviewRoutes(t *testing.T) {
	r := newAppsRig(t)
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", `{"compose":`+jsonString(gatewayApp)+`,"grants":[]}`)
	if code, _, missing := grantErrorBody(t, rec.Body.Bytes()); rec.Code != http.StatusConflict || code != "APP_GRANTS_MISSING" || len(missing) != 1 || missing[0] != "gateway" {
		t.Fatalf("missing grant: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog", `{"compose":`+jsonString(gatewayApp)+`,"grants":["gateway","root"]}`)
	if code, params, _ := grantErrorBody(t, rec.Body.Bytes()); rec.Code != http.StatusBadRequest || code != "APP_GRANT_INVALID" || params["reason"] != "unknown" {
		t.Fatalf("unknown grant: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog", `{"compose":`+jsonString(gatewayApp)+`,"trusted":true}`)
	if code, _, _ := grantErrorBody(t, rec.Body.Bytes()); rec.Code != http.StatusBadRequest || code != "REQUEST_FIELD_UNKNOWN" {
		t.Fatalf("trusted: %d %s", rec.Code, rec.Body)
	}

	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog/preview", `{"compose":`+jsonString(gatewayApp)+`}`)
	var preview dto.AppImportPreview
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &preview) != nil || !preview.Valid || !preview.Changes.New ||
		len(preview.Changes.CapabilitiesAdded) != 1 || preview.Changes.CapabilitiesAdded[0] != "gateway" {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-catalog", ""); strings.Contains(rec.Body.String(), `"chat"`) {
		t.Fatal("the preview installed the app")
	}
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog/preview", `{"compose":"name: X\n"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":false`) || !strings.Contains(rec.Body.String(), `"code":"APP_NAME_INVALID"`) {
		t.Fatalf("a bad file: %d %s", rec.Code, rec.Body)
	}
	for _, body := range []string{`{"compose":""}`, `{"compose":"x","grants":[]}`} {
		if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog/preview", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("preview %s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := r.do(r.viewer, http.MethodPost, "/api/v1/app-catalog/preview", `{"compose":"x"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("a viewer's preview: %d", rec.Code)
	}

	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog", `{"compose":`+jsonString(gatewayApp)+`,"grants":["gateway"]}`)
	var res dto.AppImportResult
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &res) != nil || len(res.App.Capabilities) != 1 ||
		res.App.Capabilities[0] != (dto.AppCapability{Name: "gateway", Risky: true, Granted: true}) {
		t.Fatalf("granted import: %d %s", rec.Code, rec.Body)
	}

	// Grants change without the file: the stored file is imported again.
	rec = r.do(r.session, http.MethodPut, "/api/v1/app-catalog/chat/grants", `{"grants":[]}`)
	if code, _, missing := grantErrorBody(t, rec.Body.Bytes()); rec.Code != http.StatusConflict || code != "APP_GRANTS_MISSING" || len(missing) != 1 || missing[0] != "gateway" {
		t.Fatalf("revoking a required grant: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodPut, "/api/v1/app-catalog/chat/grants", `{"grants":["gateway"]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"code":"APP_IMPORT_UNCHANGED"`) || !strings.Contains(rec.Body.String(), `"created":false`) {
		t.Fatalf("the same grants: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodPut, "/api/v1/app-catalog/chat/grants", `{"grants":["sandbox"]}`)
	if code, params, _ := grantErrorBody(t, rec.Body.Bytes()); rec.Code != http.StatusBadRequest || code != "APP_GRANT_INVALID" || params["reason"] != "undeclared" {
		t.Fatalf("an undeclared grant: %d %s", rec.Code, rec.Body)
	}
	for _, tc := range []struct {
		path, body string
		status     int
		code       string
	}{
		{"/api/v1/app-catalog/none/grants", `{"grants":[]}`, http.StatusNotFound, "APP_NOT_INSTALLED"},
		{"/api/v1/app-catalog/chat/grants", `{}`, http.StatusBadRequest, "FIELD_INVALID"},
		{"/api/v1/app-catalog/chat/grants", `{"grants":[],"compose":"x"}`, http.StatusBadRequest, "REQUEST_FIELD_UNKNOWN"},
	} {
		rec := r.do(r.session, http.MethodPut, tc.path, tc.body)
		if code, _, _ := grantErrorBody(t, rec.Body.Bytes()); rec.Code != tc.status || code != tc.code {
			t.Fatalf("PUT %s %s: %d %s", tc.path, tc.body, rec.Code, rec.Body)
		}
	}
	if rec := r.do(r.viewer, http.MethodPut, "/api/v1/app-catalog/chat/grants", `{"grants":["gateway"]}`); rec.Code != http.StatusForbidden {
		t.Fatalf("a viewer's change of grants: %d", rec.Code)
	}
}

// Runs of a group are listed by group and state, summarized and canceled
// together through the console's routes; the node read model answers for a
// node; bad queries are refused.
func TestJobRunGroupAndNodeResultRoutes(t *testing.T) {
	r, id := jobsRig(t)
	for _, body := range []string{
		`{"job":"soak","node_uuid":"` + r.node.UUID + `","gpus":{"rule":"count","count":2},"group":"suite-1"}`,
	} {
		rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances/"+id+"/job-runs", body)
		if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"group":"suite-1"`) ||
			!strings.Contains(rec.Body.String(), `"gpu_indexes":[0,1]`) || !strings.Contains(rec.Body.String(), `"created_via":"console"`) ||
			!strings.Contains(rec.Body.String(), `"created_by":{"id":`) {
			t.Fatalf("create: %d %s", rec.Code, rec.Body)
		}
	}
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances/"+id+"/job-runs", `{"job":"soak","node_uuid":"`+r.node.UUID+`","gpus":{"rule":"all_idle"}}`)
	if code, params, _ := grantErrorBody(t, rec.Body.Bytes()); rec.Code != http.StatusConflict || code != "APP_JOB_CARDS_SHORT" || params["idle"] != float64(1) {
		t.Fatalf("too few idle: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/app-instances/"+id+"/job-runs?group=suite-1&state=pending&state=running", "")
	if rec.Code != http.StatusOK || strings.Count(rec.Body.String(), `"group":"suite-1"`) != 1 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	for _, q := range []string{"?state=done", "?group=Bad", "?limit=0"} {
		if rec := r.do(r.session, http.MethodGet, "/api/v1/app-instances/"+id+"/job-runs"+q, ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("list %s: %d %s", q, rec.Code, rec.Body)
		}
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/app-instances/"+id+"/job-run-groups/suite-1", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) || !strings.Contains(rec.Body.String(), `"counts":{"pending":1}`) {
		t.Fatalf("group: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-instances/"+id+"/job-run-groups/suite-1/cancel", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"canceled":["jobrun-`) {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodGet, "/api/v1/app-instances/"+id+"/job-run-groups/none", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("no group: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/nodes/"+r.node.UUID+"/job-results?limit=10", "")
	if rec.Code != http.StatusOK || rec.Body.String() != `{"node_uuid":"`+r.node.UUID+`","gpus":[]}`+"\n" {
		t.Fatalf("node results: %d %q", rec.Code, rec.Body)
	}
	for path, want := range map[string]int{
		"/api/v1/nodes/missing/job-results":                     http.StatusNotFound,
		"/api/v1/nodes/" + r.node.UUID + "/job-results?limit=0": http.StatusBadRequest,
	} {
		if rec := r.do(r.session, http.MethodGet, path, ""); rec.Code != want {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := r.do(r.viewer, http.MethodGet, "/api/v1/nodes/"+r.node.UUID+"/job-results", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("a viewer's node results: %d", rec.Code)
	}
}
