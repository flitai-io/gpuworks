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
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const ppuNoCuMem = "gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1"

func TestPPUSleepUsesTheSelectedRunner(t *testing.T) {
	h, modelID := hostBackingFixture(t, "ppu", "PPU ZW810E")
	h.d.MetricsLatest = metricsFor("host-node", 256*hostGiB, 7*hostGiB)
	request := func(image string, enabled bool) string {
		return fmt.Sprintf(`{"name":"ppu-sleep-check","model_id":%d,"node_uuid":"host-node","engine":"vllm","image":%q,"sleepable":%t}`, modelID, image, enabled)
	}
	body := request(ppuNoCuMem, true)
	wire := evaluateWire(t, h, body)
	var yield dto.Eligibility
	if err := json.Unmarshal(wire["yield_policy_eligible"], &yield); err != nil || yield.OK || yield.Reason != messages.ErrorSleepEngineUnsupported {
		t.Errorf("yield eligibility=%s, err=%v", wire["yield_policy_eligible"], err)
	}
	errs := fieldErrorsOf(t, wire)
	if string(wire["ok"]) != "false" || len(errs) != 1 || errs[0].Field != "sleepable" || errs[0].Code != messages.ErrorSleepEngineUnsupported {
		t.Errorf("evaluate ok=%s errors=%s", wire["ok"], wire["errors"])
	}
	rec := httptest.NewRecorder()
	h.createDeployment(rec, asDeploymentCaller(httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body))))
	var got struct {
		Code string `json:"code"`
	}
	if rec.Code != http.StatusBadRequest || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Code != messages.ErrorSleepEngineUnsupported {
		t.Errorf("create status=%d, code=%q", rec.Code, got.Code)
	}
	for _, other := range []string{request(ppuNoCuMem, false), request("gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r2", true)} {
		w := evaluateWire(t, h, other)
		if string(w["ok"]) != "true" {
			t.Errorf("control %s errors=%s", other, w["errors"])
		}
	}
}

func TestPPUSleepEditorChecksReplacementImage(t *testing.T) {
	h, modelID := hostBackingFixture(t, "ppu", "PPU ZW810E")
	id := hostBackingDeployment(t, h, modelID)
	draft, _ := getDraft(t, h, id)
	edit := draft.Deployment
	edit.Sleepable = true
	edit.Image = ppuNoCuMem
	for _, dry := range []bool{true, false} {
		status, body := putEdit(t, h, id, dto.DeploymentEditRequest{Deployment: edit, BaseRevision: draft.Revision}, dry)
		var refusal struct {
			Code string `json:"code"`
		}
		if status != http.StatusBadRequest || json.Unmarshal([]byte(body), &refusal) != nil || refusal.Code != messages.ErrorSleepEngineUnsupported {
			t.Fatalf("dry run %v: status=%d, code=%q", dry, status, refusal.Code)
		}
	}
	if row, _ := h.d.Store.GetDeployment(id); row.Sleepable || row.Image == ppuNoCuMem {
		t.Fatal("refused edit changed deployment")
	}
}

func TestPPUSleepScheduleCannotOfferUnsupportedRunner(t *testing.T) {
	dep := &store.Deployment{Engine: "vllm", Sleepable: true, Image: ppuNoCuMem, NNodes: 1}
	caps := planning.ScheduleCapabilitiesOf(dep)
	if caps.Sleep != messages.ErrorSleepEngineUnsupported || caps.Wake != caps.Sleep || planning.YieldPolicyRefusal(dep) != caps.Sleep {
		t.Fatalf("schedule=%+v yield=%s", caps, planning.YieldPolicyRefusal(dep))
	}
	dep.Image = "gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r2"
	if supported := planning.ScheduleCapabilitiesOf(dep); supported.Sleep != "" || supported.Wake != "" || planning.YieldPolicyRefusal(dep) != "" {
		t.Fatalf("supported runner refused: %+v", supported)
	}
}
