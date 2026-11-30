package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

func TestPluginChatRejectsWrongDeploymentAndChangedGeneration(t *testing.T) {
	rig := newKeyScopeRig(t)
	acct := NewAccountant(nil, rig.p.log)
	rig.p.SetAccountant(acct)
	dep, err := rig.st.GetDeployment(rig.alpha)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.SetModelInferenceConfig(dep.ModelID, `[{"type":"openai.chat"}]`, `["text"]`); err != nil {
		t.Fatal(err)
	}
	model, err := rig.st.GetModel(dep.ModelID)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := rig.st.CreateInstance(&store.Instance{
		UUID: "bound-replica", DeploymentID: dep.ID, NodeID: dep.NodeID, State: proto.InstRunning,
		ContainerID: "generation-one", APIPort: 30010, DesiredStateJSON: `{"launch":{"argv":["--max-model-len","16384"]}}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	binding := extapi.HostModelBinding{
		Instance: inst.UUID, DeploymentID: dep.ID, Epoch: deployment.PluginModel(dep, model, inst).InstanceEpoch,
	}
	send := func(b extapi.HostModelBinding) (int, string) {
		req := httptest.NewRequest("POST", "/host/v1/deployments/1/chat/completions",
			strings.NewReader(`{"model":"alpha","messages":[]}`))
		rec := httptest.NewRecorder()
		rig.p.PluginChat(rec, req, b)
		return rec.Code, rec.Body.String()
	}
	different := binding
	different.DeploymentID = rig.beta
	if status, _ := send(different); status < 400 || rig.upstreamHits.Load() != 0 {
		t.Fatalf("wrong deployment: HTTP %d and %d upstream requests", status, rig.upstreamHits.Load())
	}
	if status, _ := send(binding); status != http.StatusOK || rig.upstreamHits.Load() != 1 {
		t.Fatalf("valid binding: HTTP %d and %d upstream requests", status, rig.upstreamHits.Load())
	}
	if err := rig.st.UpdateInstanceStatus(proto.InstanceStatus{
		UUID: inst.UUID, State: proto.InstRunning, ContainerID: inst.ContainerID, Ports: []int{inst.APIPort}, SleepLevel: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if status, body := send(binding); status != http.StatusServiceUnavailable || !strings.Contains(body, "INSTANCE_ASLEEP") || rig.upstreamHits.Load() != 1 {
		t.Fatalf("sleeping bound replica: HTTP %d %s, upstream hits %d", status, body, rig.upstreamHits.Load())
	}
	acct.mu.Lock()
	counts := acct.counters[dep.ID]
	acct.mu.Unlock()
	if counts == nil || counts.classTotals[classAsleep] != 1 || counts.classTotals[class5xx] != 0 {
		t.Fatalf("sleep refusal accounting: %+v", counts)
	}
	if err := rig.st.UpdateInstanceStatus(proto.InstanceStatus{
		UUID: inst.UUID, State: proto.InstRunning, ContainerID: "generation-two", Ports: []int{inst.APIPort},
	}); err != nil {
		t.Fatal(err)
	}
	if status, body := send(binding); status != http.StatusNotFound || !strings.Contains(body, "INSTANCE_MODEL_MISMATCH") || rig.upstreamHits.Load() != 1 {
		t.Fatalf("stale binding: HTTP %d and %d upstream requests", status, rig.upstreamHits.Load())
	}
}
