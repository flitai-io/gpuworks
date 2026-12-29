package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/modelmeta"
)

// GWKS-1238: Management write endpoints must reject a top-level JSON null
// request body with 400 REQUEST_FIELD_TYPE (field="body", expected="object")
// instead of silently applying zero values or defaults.
func TestAdminWriteEndpointsRejectNullRequestBody(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })

	// 1. Enable MCP, then send raw `null`: MCP must remain enabled.
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/mcp/settings", `{"enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("enable mcp = %d %s", rec.Code, rec.Body)
	}
	rec := rig.do(rig.session, http.MethodPut, "/api/v1/mcp/settings", `null`)
	assertNullBodyRefused(t, "PUT /api/v1/mcp/settings", rec)

	statusRec := rig.do(rig.session, http.MethodGet, "/api/v1/mcp/status", "")
	if statusRec.Code != http.StatusOK {
		t.Fatalf("get mcp status = %d %s", statusRec.Code, statusRec.Body)
	}
	var mcpStatus struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(statusRec.Body.Bytes(), &mcpStatus); err != nil || !mcpStatus.Enabled {
		t.Fatalf("mcp status after null PUT = %s (err=%v), want enabled=true", statusRec.Body, err)
	}

	// 2. Customize terminal settings, then send raw `null`: settings must NOT reset to defaults.
	customTerminal := `{"enabled":false,"idle_timeout_min":30,"grace_sec":10,"max_per_node":2,"max_global":8}`
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/settings/terminal", customTerminal); rec.Code != http.StatusOK {
		t.Fatalf("put terminal settings = %d %s", rec.Code, rec.Body)
	}
	rec = rig.do(rig.session, http.MethodPut, "/api/v1/settings/terminal", `null`)
	assertNullBodyRefused(t, "PUT /api/v1/settings/terminal", rec)

	settingsRec := rig.do(rig.session, http.MethodGet, "/api/v1/settings", "")
	if settingsRec.Code != http.StatusOK {
		t.Fatalf("get settings = %d %s", settingsRec.Code, settingsRec.Body)
	}
	var settings struct {
		Terminal struct {
			Enabled        bool `json:"enabled"`
			IdleTimeoutMin int  `json:"idle_timeout_min"`
			GraceSec       int  `json:"grace_sec"`
			MaxPerNode     int  `json:"max_per_node"`
			MaxGlobal      int  `json:"max_global"`
		} `json:"terminal"`
	}
	if err := json.Unmarshal(settingsRec.Body.Bytes(), &settings); err != nil {
		t.Fatalf("unmarshal settings %s: %v", settingsRec.Body, err)
	}
	if settings.Terminal.Enabled || settings.Terminal.IdleTimeoutMin != 30 || settings.Terminal.GraceSec != 10 ||
		settings.Terminal.MaxPerNode != 2 || settings.Terminal.MaxGlobal != 8 {
		t.Fatalf("terminal settings were mutated by null PUT: %+v", settings.Terminal)
	}

	// 3. Other admin write endpoints also refuse raw `null` identically to `[]`.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPatch, "/api/v1/branding"},
		{http.MethodPatch, "/api/v1/security/settings"},
		{http.MethodPut, "/api/v1/settings/deployment"},
	} {
		rec := rig.do(rig.session, tc.method, tc.path, `null`)
		assertNullBodyRefused(t, tc.method+" "+tc.path, rec)
	}
}

func assertNullBodyRefused(t *testing.T, label string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("%s with null body = %d %s, want 400", label, rec.Code, rec.Body)
	}
	ans := answerOf(t, rec)
	if ans.Code != ErrorRequestFieldType || ans.Params["field"] != "body" || ans.Params["expected"] != "object" {
		t.Fatalf("%s with null body answer = %+v, want %s field=body expected=object", label, ans, ErrorRequestFieldType)
	}
}

// GWKS-1240: POST /api/v1/evaluate with a negative uint field (model_id: -1)
// must report the JSON field name "model_id", never the internal Go embedded
// struct prefix "DeployRequest.model_id".
func TestEvaluateNegativeModelIDReportsJSONFieldName(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })

	for _, tc := range []struct {
		name     string
		path     string
		body     string
		field    string
		expected string
	}{
		{"evaluate negative model_id", "/api/v1/evaluate", `{"model_id":-1}`, "model_id", "number"},
		{"deployments negative model_id", "/api/v1/deployments", `{"model_id":-1}`, "model_id", "number"},
		{"evaluate string model_id", "/api/v1/evaluate", `{"model_id":"1"}`, "model_id", "number"},
		{"evaluate fractional model_id", "/api/v1/evaluate", `{"model_id":1.5}`, "model_id", "integer"},
		{"evaluate negative deployment_id", "/api/v1/evaluate", `{"deployment_id":-1}`, "deployment_id", "number"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := rig.do(rig.session, http.MethodPost, tc.path, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s %s = %d %s, want 400", tc.path, tc.body, rec.Code, rec.Body)
			}
			ans := answerOf(t, rec)
			if ans.Code != ErrorRequestFieldType || ans.Params["field"] != tc.field || ans.Params["expected"] != tc.expected {
				t.Fatalf("%s %s answer = %+v, want %s field=%q expected=%q", tc.path, tc.body, ans, ErrorRequestFieldType, tc.field, tc.expected)
			}
		})
	}
}

// GWKS-1242: POST /api/v1/models must restrict source to public hubs
// (huggingface/modelscope, keeping MODEL_SOURCE_URL_REQUIRED for url) and
// refuse negative weight_bytes instead of silently clamping to 0.
func TestCreateModelValidatesSourceEnumAndWeightBytes(t *testing.T) {
	rig := newTokenRig(t, func(d *Deps) {
		d.FetchModelMeta = func(context.Context, string, string, string, string, []string) (*modelmeta.Meta, error) {
			return &modelmeta.Meta{}, nil
		}
	})
	t.Cleanup(func() { _ = rig.st.Close() })

	for _, tc := range []struct {
		name  string
		body  string
		code  string
		field string
	}{
		{
			name:  "unknown source enum",
			body:  `{"source":"bogus-zzz","source_id":"org/probe"}`,
			code:  ErrorFieldInvalid,
			field: "source",
		},
		{
			name:  "local source on public repository route",
			body:  `{"source":"local","source_id":"/tmp/somepath"}`,
			code:  ErrorFieldInvalid,
			field: "source",
		},
		{
			name: "url source directs to directory URL route",
			body: `{"source":"url","source_id":"org/probe"}`,
			code: ErrorModelSourceURLRequired,
		},
		{
			name:  "negative weight_bytes with browser_metadata",
			body:  `{"source":"huggingface","source_id":"org/probe2","browser_metadata":true,"weight_bytes":-123}`,
			code:  ErrorFieldInvalid,
			field: "weight_bytes",
		},
		{
			name:  "negative weight_bytes without browser_metadata",
			body:  `{"source":"huggingface","source_id":"org/probe3","weight_bytes":-123}`,
			code:  ErrorFieldInvalid,
			field: "weight_bytes",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := rig.do(rig.session, http.MethodPost, "/api/v1/models", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("POST /models %s = %d %s, want 400", tc.body, rec.Code, rec.Body)
			}
			ans := answerOf(t, rec)
			if ans.Code != tc.code {
				t.Fatalf("POST /models %s code = %q (%+v), want %q", tc.body, ans.Code, ans, tc.code)
			}
			if tc.field != "" && ans.Params["field"] != tc.field {
				t.Fatalf("POST /models %s field = %v (%+v), want %q", tc.body, ans.Params["field"], ans, tc.field)
			}
		})
	}

	// None of the refused requests may have persisted a model.
	models, err := rig.st.ListModels()
	if err != nil || len(models) != 0 {
		t.Fatalf("persisted models after refused requests = %+v (err=%v), want none", models, err)
	}

	// Valid public hubs and non-negative weight_bytes still succeed.
	for _, body := range []string{
		`{"source":"huggingface","source_id":"org/ok-zero","browser_metadata":true,"weight_bytes":0}`,
		`{"source":"huggingface","source_id":"org/ok-sized","browser_metadata":true,"weight_bytes":4096}`,
		`{"source":"modelscope","source_id":"org/ok-ms"}`,
	} {
		rec := rig.do(rig.session, http.MethodPost, "/api/v1/models", body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST /models %s = %d %s, want 201", body, rec.Code, rec.Body)
		}
	}
}
