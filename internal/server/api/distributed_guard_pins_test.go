package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/store"
)

func distributedGuardTemplate(t *testing.T, r *autoRig, engine, image, rule string) uint {
	t.Helper()
	placement := jsonOf(t, map[string]string{"language": "starlark", "resolver": rule})
	spec := store.InferenceSpecRow{Name: "trial", Scenario: "balanced", Engine: engine, Image: image, WeightBytes: 1 << 30, Quantization: "bf16", Placement: placement, WeightSources: `[{"provider":"huggingface","repo_id":"org/auto"}]`, GPUs: `{"vendor":"nvidia"}`}
	err := r.st.ReconcileInferenceCatalog([]store.InferenceModel{{ModelID: "org/auto", DisplayTitle: "Test", Architecture: "qwen3", Source: "upstream", Specs: []store.InferenceSpecRow{spec}}})
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := r.st.InferenceModelByModelID("org/auto")
	if err != nil {
		t.Fatal(err)
	}
	return tpl.ID
}

func TestDistributedGuardKeepsEveryPinnedCard(t *testing.T) {
	r := newAutoRig(t, 2)
	tpl := distributedGuardTemplate(t, r, "vllm", "vllm/vllm-openai:v0.25.1", "def resolve(gpu):\n    if gpu.nnodes != 2: return reject('requires two hosts')\n    return {}")
	body := fmt.Sprintf(`{"name":"pinned","model_id":%d,"engine":"vllm","template_id":%d,"template_spec_source":"upstream","template_spec_name":"trial","nnodes":2,"node_uuid":"au-1","node_uuids":["au-1","au-2"],"placement_mode":"manual","placement":{"gpus":[0,1],"pp":1}}`, r.modelID, tpl)
	status, _, ev := autoEvaluate(t, r, body)
	if status != 200 || !ev.OK || ev.Parallelism == nil || ev.Parallelism.TP != 4 || ev.Parallelism.GPUsPerNode != 2 {
		t.Fatalf("evaluate %d %+v: %+v", status, ev.Parallelism, ev.Errors)
	}
	// An occupied card can be queued. Saving must retain the previewed layout.
	r.occupy(t, "au-2", 1)
	dep := r.mustCreate(t, body)
	row, err := r.st.GetDeployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		TP, PP int
		GPUs   []int
	}
	if err := json.Unmarshal([]byte(row.Placement), &p); err != nil {
		t.Fatal(err)
	}
	if p.TP != 4 || p.PP != 1 || !slices.Equal(p.GPUs, []int{0, 1}) {
		t.Fatalf("stored %s", row.Placement)
	}
}

func TestGuardRejectsTwoFixedHostsBeforeCreate(t *testing.T) {
	r := newAutoRig(t, 2)
	tpl := distributedGuardTemplate(t, r, "vllm", "vllm/vllm-openai:v0.25.1", "def resolve(gpu):\n    if gpu.nnodes != 1: return reject('single host only')\n    return {}")
	body := fmt.Sprintf(`{"name":"single-host","model_id":%d,"engine":"vllm","template_id":%d,"template_spec_source":"upstream","template_spec_name":"trial","nnodes":2,"node_uuid":"au-1","node_uuids":["au-1","au-2"],"placement":{"tp":2,"pp":1}}`, r.modelID, tpl)
	status, _, ev := autoEvaluate(t, r, body)
	if status != 200 || ev.OK {
		t.Fatalf("evaluate %d, ok %v", status, ev.OK)
	}
	rec, _ := r.create(t, body)
	code, _ := errorBody(t, rec.Body.String())
	if rec.Code != 400 || code != "DISTRIBUTED_PARALLELISM_UNAVAILABLE" || r.deployments(t) != 0 {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
}
