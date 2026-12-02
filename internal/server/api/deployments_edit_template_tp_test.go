package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestMultiNodeEditAppliesSavedTemplateTPWhenEngineIsOmitted(t *testing.T) {
	r := newAutoRig(t, 2)
	model := store.InferenceModel{ModelID: "org/auto", Source: "upstream", Specs: []store.InferenceSpecRow{{
		Name: "tp4", Engine: "vllm", Scenario: "balanced", Image: "vllm/vllm-openai:v0.25.1", Quantization: "bf16", WeightBytes: 1 << 30,
		WeightSources: `[{"provider":"huggingface","repo_id":"org/auto","revision":"main"}]`,
		GPUs:          `{"vendor":"nvidia"}`,
		Placement:     `{"language":"starlark","resolver":"def resolve(gpu):\n    return {\"TP_SIZE\": 4}"}`,
	}}}
	if err := r.st.ReconcileInferenceCatalog([]store.InferenceModel{model}); err != nil {
		t.Fatal(err)
	}
	template, err := r.st.InferenceModelByModelID(model.ModelID)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"name":"template-tp4","model_id":%d,"engine":"vllm","template_id":%d,"template_spec_name":"tp4","nnodes":2,"node_uuids":["au-1","au-2"],"placement":{"tp":4,"pp":1}}`, r.modelID, template.ID)
	out := r.mustCreate(t, body)
	path := fmt.Sprintf("/api/v1/deployments/%d", out.ID)
	rec := r.do(r.session, http.MethodGet, path+"/draft", "")
	var draft dto.DeploymentDraft
	if err := json.Unmarshal(rec.Body.Bytes(), &draft); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("draft=%d %s, %v", rec.Code, rec.Body.String(), err)
	}
	storedBefore, err := r.st.GetDeployment(out.ID)
	if err != nil {
		t.Fatal(err)
	}
	draft.Deployment.Engine = ""
	for _, tc := range []struct {
		name               string
		doc                *placement.Document
		args, code, source string
	}{
		{"placement", &placement.Document{TP: intp(2), PP: intp(2)}, "", messages.ErrorDistributedTemplateTPMismatch, "placement"},
		{"command", &placement.Document{TP: intp(4), PP: intp(1)}, "--tensor-parallel-size 2 --pipeline-parallel-size 2", messages.ErrorDistributedTemplateTPMismatch, "command"},
		{"pins first", &placement.Document{GPUs: []int{0}, TP: intp(2), PP: intp(2)}, "", messages.ErrorPlacementParallelCardsMismatch, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft.Deployment.Placement = tc.doc
			draft.Deployment.ExtraArgs = tc.args
			edit := jsonOf(t, dto.DeploymentEditRequest{Deployment: draft.Deployment, BaseRevision: draft.Revision})
			for _, suffix := range []string{"?dry_run=1", ""} {
				rec := r.do(r.session, http.MethodPut, path+suffix, edit)
				var refusal struct {
					Code   string
					Params map[string]any
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil || rec.Code != http.StatusBadRequest || refusal.Code != tc.code {
					t.Fatalf("edit%s=%d %s (%v)", suffix, rec.Code, rec.Body, err)
				}
				if tc.source != "" && (refusal.Params["source"] != tc.source || refusal.Params["required"] != float64(4) || refusal.Params["actual"] != float64(2)) {
					t.Fatalf("params=%v", refusal.Params)
				}
			}
		})
	}
	stored, err := r.st.GetDeployment(out.ID)
	if err != nil || stored.Placement != storedBefore.Placement || stored.ExtraArgs != storedBefore.ExtraArgs {
		t.Fatalf("invalid edit persisted: %+v / %v", stored, err)
	}
}
