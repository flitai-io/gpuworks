package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/proxy"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestPlaygroundCatalogInputsDuringRolloutDrain(t *testing.T) {
	st, err := store.Open("file:playground_rollout_drain?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("node", store.HashToken("token"), "node")
	if err != nil {
		t.Fatal(err)
	}
	gateway := proxy.New(nil, nil, nil, nil, 0)
	t.Cleanup(gateway.Close)
	api := &apiHandlers{d: Deps{Store: st, Gateway: GatewayState{UndrainedInstances: gateway.UndrainedInstances}}}
	add := func(name string, args []string) uint {
		t.Helper()
		m, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "google/" + name, Name: name, Revision: "main",
			Operations: `[{"type":"openai.chat"}]`, InputModalities: `["text","image"]`})
		if err != nil {
			t.Fatal(err)
		}
		// Older installations can contain active deployments with the same name.
		d := &store.Deployment{ModelID: m.ID, NodeID: node.ID, ServedName: "translation", Engine: "vllm", State: store.DeployActive}
		if err := st.DB().Create(d).Error; err != nil {
			t.Fatal(err)
		}
		state, err := json.Marshal(proto.InstanceDesiredState{ResolvedLaunch: proto.ResolvedLaunch{Argv: args}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateInstance(&store.Instance{DeploymentID: d.ID, NodeID: node.ID, UUID: name, APIPort: 30000, State: proto.InstRunning, DesiredStateJSON: string(state)}); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	check := func(wantID uint, want ...string) {
		t.Helper()
		rec := httptest.NewRecorder()
		api.playgroundModels(rec, httptest.NewRequest(http.MethodGet, "/api/v1/playground/models", nil))
		var catalog dto.PlaygroundCatalog
		if err := json.Unmarshal(rec.Body.Bytes(), &catalog); err != nil || rec.Code != 200 || len(catalog.Models) != 1 {
			t.Fatalf("HTTP %d %s", rec.Code, rec.Body)
		}
		got := catalog.Models[0]
		if got.DeploymentID != wantID || !slices.Equal(got.InputModalities, want) {
			t.Errorf("deployment %d inputs %v, want %d %v", got.DeploymentID, got.InputModalities, wantID, want)
		}
	}
	older := add("optimized", []string{"--chat-template", "/tmp/gpuworks-translategemma-text-only.jinja", "--limit-mm-per-prompt", `{"image":0}`})
	newer := add("google", []string{"--limit-mm-per-prompt.image", "1"})
	check(newer, "text")
	gateway.SetDraining(newer, []string{"google"}, true)
	check(older, "text")
	gateway.SetDraining(newer, []string{"google"}, false)
	gateway.SetDraining(older, []string{"optimized"}, true)
	check(newer, "text", "image")
}
