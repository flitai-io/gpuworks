package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestUnknownParserRejectedBeforeDeployment(t *testing.T) {
	h, st := automaticPlacementFixture(t)
	body := fmt.Sprintf(`{"name":"check-params","model_id":%d,"engine":"vllm","image":"example/vllm:test","node_uuid":"auto-big","quick_params":{"max_model_len":2048,"tool_call_parser":"bogus"}}`, automaticPlacementModel(t, st))
	rec := httptest.NewRecorder()
	h.evaluate(rec, httptest.NewRequest(http.MethodPost, "/api/v1/evaluate", strings.NewReader(body)))
	var preview dto.EvaluateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || preview.OK || len(preview.Errors) != 1 || preview.Errors[0].Field != "tool_call_parser" {
		t.Fatalf("evaluate = %d, errors = %+v", rec.Code, preview.Errors)
	}
	rec = httptest.NewRecorder()
	h.createDeployment(rec, asDeploymentCaller(httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	if deps, err := st.ListDeployments(); err != nil || len(deps) != 0 {
		t.Fatalf("refused create left deployments: %v %v", deps, err)
	}
}

func TestParserWarningsUseTemplateAndSelectedImage(t *testing.T) {
	st, h, fixture, templateID := templateImageFixture(t, "parser_warnings")
	fixture.Specs[0].Args = `["--max-model-len","2048","--tool-call-parser","qwen4","--reasoning-parser","qwen4","--enable-auto-tool-choice"]`
	fixture.Specs[0].Image = "vllm/vllm-openai:qwen4"
	if err := st.ReconcileInferenceCatalog([]store.InferenceModel{fixture}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		image, quick string
		warn         bool
	}{
		{"", "{}", false},
		{"gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1", "{}", true},
		{"quay.io/gpuworks/gpuworks-runner:cuda13.2-vllm0.35.0-r1", "{}", true},
		{"gpuworks/gpuworks-runner:cuda13.2-vllm0.35.0-r2", "{}", true},
		{"gpuworks/gpuworks-runner@sha256:4f8ede6850009b356bbc25ef0844dbde8fe2583d2b754968ce9776eb4b16e55b", "{}", true},
		{"gpuworks/gpuworks-runner:cuda13.2-vllm0.36.0-r1", "{}", false},
		{"other.local/team/vllm:0.34.0", "{}", false},
		{"gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1", `{"tool_call_parser":"hermes","reasoning_parser":"glm45"}`, false},
		{"gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1", `{"tool_call_parser":"hermes"}`, true},
	} {
		body := fmt.Sprintf(`{"template_id":%d,"template_spec_source":"upstream","template_spec_name":"plain","node_uuid":"parser_warnings-node","image":%q,"quick_params":%s,"placement":{}}`, templateID, tt.image, tt.quick)
		rec := httptest.NewRecorder()
		h.evaluate(rec, httptest.NewRequest(http.MethodPost, "/api/v1/evaluate", strings.NewReader(body)))
		var preview dto.EvaluateResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || !preview.OK {
			t.Fatalf("evaluate %q: %d %+v", tt.image, rec.Code, preview.Errors)
		}
		found := false
		for _, w := range preview.Warnings {
			if w.Code == messages.WarningImageParserUnsupported && w.Params["parser"] == "qwen4" && w.Params["image"] == tt.image {
				found = true
			}
		}
		if found != tt.warn {
			t.Errorf("image=%s: warning=%v want=%v, warnings=%v", tt.image, found, tt.warn, preview.Warnings)
		}
	}
}

func TestCustomQwen3ParserReportsTokenizerRequirement(t *testing.T) {
	h, st := automaticPlacementFixture(t)
	modelID := automaticPlacementModel(t, st)
	for _, tc := range []struct{ name, fields string }{
		{"quick_params", `"quick_params":{"max_model_len":2048,"reasoning_parser":"qwen3"}`},
		{"extra_args", `"quick_params":{"max_model_len":2048},"extra_args":"--reasoning-parser qwen3"`},
		{"extra_args_inline", `"quick_params":{"max_model_len":2048},"extra_args":"--reasoning_parser=qwen3"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"name":"parser-tokens","model_id":%d,"engine":"vllm","image":"example/vllm:test","node_uuid":"auto-big",%s}`, modelID, tc.fields)

			rec := httptest.NewRecorder()
			h.evaluate(rec, httptest.NewRequest(http.MethodPost, "/api/v1/evaluate", strings.NewReader(body)))
			var preview dto.EvaluateResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, w := range preview.Warnings {
				if w.Code == messages.WarningReasoningParserTokensUnverified && w.Params["parser"] == "qwen3" {
					found = true
				}
			}
			if rec.Code != http.StatusOK || !preview.OK || !found {
				t.Fatalf("expected a nonblocking tokenizer warning, ok=%t, errors=%+v, warnings=%v", preview.OK, preview.Errors, preview.Warnings)
			}
		})
	}
}

func TestTemplateReasoningParserUsesCanonicalKey(t *testing.T) {
	st, h, fixture, tid := templateImageFixture(t, "parser_spelling")
	fixture.Specs[0].Args = `["--max-model-len","2048","--reasoning_parser","qwen3"]`
	if err := st.ReconcileInferenceCatalog([]store.InferenceModel{fixture}); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"template_id":%d,"template_spec_source":"upstream","template_spec_name":"plain","node_uuid":"parser_spelling-node","quick_params":{"reasoning_parser":"qwen3"},"placement":{}}`, tid)
	rec := httptest.NewRecorder()
	h.evaluate(rec, httptest.NewRequest(http.MethodPost, "/api/v1/evaluate", strings.NewReader(body)))
	var got dto.EvaluateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || !got.OK || got.TemplateParams["reasoning_parser"] != "qwen3" {
		t.Fatalf("template parser not materialized: %d %+v %v", rec.Code, got.Errors, got.TemplateParams)
	}
	for _, w := range got.Warnings {
		if w.Code == messages.WarningReasoningParserTokensUnverified {
			t.Fatalf("repeating the template parser must not warn: %v", w)
		}
	}
}
