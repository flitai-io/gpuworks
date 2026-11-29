package pluginmodel

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

type modelStore struct{}

func (modelStore) NodeByID(uint) (*store.Node, error) { return &store.Node{UUID: "node"}, nil }

func (modelStore) GetDeployment(id uint) (*store.Deployment, error) {
	return &store.Deployment{ID: id, ModelID: id, ServedName: "same-name"}, nil
}
func (modelStore) GetModel(id uint) (*store.Model, error) {
	return &store.Model{ID: id, Source: "local", SourceID: "model", Operations: `[{"type":"openai.chat"}]`}, nil
}
func (modelStore) InstancesForDeployment(id uint) ([]store.Instance, error) {
	inst := store.Instance{UUID: "replica", DeploymentID: id, NodeID: 1, ContainerID: "container",
		State: proto.InstRunning, APIPort: 3333, DesiredStateJSON: `{"launch":{"argv":["--max-model-len","16384"]}}`}
	return []store.Instance{inst}, nil
}

func TestPluginModelScopeAndDispatch(t *testing.T) {
	var got extapi.HostModelBinding
	locked := false
	catalogReader := deployment.PluginModelCatalog{Store: modelStore{}, Online: func(string) bool { return true }}
	service := Service{
		Allow: map[string][]uint{"acme_work": {7}}, Catalog: catalogReader.Deployment,
		Chat: func(w http.ResponseWriter, r *http.Request, binding extapi.HostModelBinding) {
			got = binding
			w.WriteHeader(http.StatusNoContent)
		},
		Locked: func() bool { return locked }, Log: slog.New(slog.DiscardHandler),
	}
	catalog := httptest.NewRecorder()
	service.ServePluginModel(catalog, httptest.NewRequest("GET", extapi.PathHostModels, nil), "acme_work")
	var out extapi.HostModels
	if err := json.Unmarshal(catalog.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Models) != 1 || !out.Models[0].Ready || out.Models[0].ContextWindow != 16384 || out.Models[0].DeploymentID != "7" {
		t.Fatalf("catalog = %+v", out)
	}
	chat := func(id string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", extapi.PathHostDeployment+id+extapi.HostChatSuffix, strings.NewReader(`{"model":"same-name","messages":[]}`))
		req.Header.Set(extapi.HeaderHostInstance, out.Models[0].ID)
		req.Header.Set(extapi.HeaderInstanceEpoch, out.Models[0].InstanceEpoch)
		service.ServePluginModel(rec, req, "acme_work")
		return rec.Code
	}
	if status := chat("8"); status != http.StatusForbidden || got.DeploymentID != 0 {
		t.Fatalf("unauthorized deployment = %d, binding = %+v", status, got)
	}
	if status := chat("7"); status != http.StatusNoContent || got.DeploymentID != 7 || got.Epoch != out.Models[0].InstanceEpoch {
		t.Fatalf("authorized deployment = %d, binding = %+v", status, got)
	}
	locked = true
	if status := chat("7"); status != http.StatusForbidden {
		t.Fatalf("platform lock = %d", status)
	}
}
