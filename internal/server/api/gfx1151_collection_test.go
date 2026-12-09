package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestGFX1151CollectionImportEvaluateAndCreate(t *testing.T) {
	raw, err := os.ReadFile("../../../build/inference-templates/gfx1151/rocm-models.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ repo, engine, spec, scenario string }{
		{"Qwen/Qwen3.8-27B", "vllm", "bf16-vllm-034-gfx1151", "throughput"},
		{"Qwen/Qwen3.8-27B", "sglang", "bf16-sglang-rocm724-gfx1151", "throughput"},
		{"jcbtc/Inkling-2-Mini-CIRU-Halo-Agent-gfx1151", "callable", "ciru-vllm-034-inkling-gfx1151", "throughput"},
		{"turboderp/Qwen3.8-Flash-Next-exl3", "callable", "exl3-crucible-0.39.0-gfx1151", "balanced"},
	} {
		t.Run(tc.spec, func(t *testing.T) {
			h, _ := evaluateFixtureWorld(t)
			h.d.Online = func(string) bool { return true }
			imported := httptest.NewRecorder()
			h.importInferenceTemplates(imported, httptest.NewRequest(http.MethodPost, "/api/v1/inference-templates/import", bytes.NewReader(raw)))
			if imported.Code != http.StatusOK {
				t.Fatalf("import: %d %s", imported.Code, imported.Body.String())
			}
			st := h.d.Store
			const node = "amd-collection"
			n, err := st.RegisterNode(node, store.HashToken("fixture"), node)
			if err != nil {
				t.Fatal(err)
			}
			status := proto.NodeStatus{Sys: proto.SysInfo{Hostname: node, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "amd", Framework: "rocm", FrameworkVersion: "10.0"}, GPUs: []proto.GPUInfo{{Name: "Radeon 8060S", Vendor: "amd", ArchID: "gfx1151", Healthy: true, MemoryTotalBytes: 128 << 30}}}
			if err := st.UpdateNodeStatus(node, status); err != nil {
				t.Fatal(err)
			}
			template, err := st.InferenceModelByModelID(tc.repo)
			if err != nil {
				t.Fatal(err)
			}
			m, err := st.UpsertModel(&store.Model{Name: tc.repo, Source: "huggingface", SourceID: tc.repo, Operations: `[{"type":"openai.chat"}]`, WeightBytes: 51 << 30})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.UpsertModelFile(&store.ModelFile{NodeID: n.ID, ModelID: m.ID, State: proto.MFPresent, Path: "/models/fixture"}); err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(map[string]any{"name": "gfx1151-test", "served_name": "gfx1151-test", "model_id": m.ID, "template_id": template.ID, "template_spec_source": "user", "node_uuid": node, "target_vendor": "amd", "engine": tc.engine, "scenario": tc.scenario})
			if err != nil {
				t.Fatal(err)
			}
			for _, ep := range []struct {
				path    string
				handler http.HandlerFunc
				status  int
			}{{"/api/v1/evaluate", h.evaluate, 200}, {"/api/v1/deployments", h.createDeployment, 201}} {
				rec := httptest.NewRecorder()
				ep.handler(rec, asDeploymentCaller(httptest.NewRequest(http.MethodPost, ep.path, bytes.NewReader(body))))
				var resp struct {
					Spec  string `json:"template_spec_name"`
					Image string `json:"image"`
				}
				if rec.Code != ep.status || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.Spec != tc.spec || !strings.HasPrefix(resp.Image, "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:") || !strings.Contains(resp.Image, "@sha256:") {
					t.Fatalf("%s: want %d and %s, got %d %.1200s", ep.path, ep.status, tc.spec, rec.Code, rec.Body.String())
				}
				if ep.status == http.StatusCreated && strings.HasPrefix(tc.spec, "exl3-crucible-") {
					checkCruciblePlaygroundImages(t, h, m.ID, template.ID, n.ID, node, resp.Image)
				}
			}
		})
	}
}

func checkCruciblePlaygroundImages(t *testing.T, h *apiHandlers, modelID, templateID, nodeID uint, node, pinned string) {
	t.Helper()
	tagged, digest, ok := strings.Cut(pinned, "@")
	if !ok {
		t.Fatalf("missing manifest digest in %q", pinned)
	}
	repo := tagged[:strings.LastIndex(tagged, ":")]
	for _, tc := range []struct {
		name, image string
		restricted  bool
	}{
		{"digest-only", repo + "@" + digest, true}, {"different-digest", repo + "@sha256:" + strings.Repeat("0", 64), false}, {"tag-only", tagged, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dep := createTemplateDeployment(t, h, map[string]any{"name": tc.name, "served_name": tc.name, "model_id": modelID, "template_id": templateID, "template_spec_source": "user", "node_uuid": node, "target_vendor": "amd", "engine": "callable", "scenario": "balanced", "image": tc.image})
			if _, err := h.d.Store.CreateInstance(&store.Instance{NodeID: nodeID, DeploymentID: dep.ID, UUID: tc.name, Image: dep.Image, APIPort: 31234, State: proto.InstRunning}); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			h.playgroundModels(rec, asDeploymentCaller(httptest.NewRequest(http.MethodGet, "/api/v1/playground/models", nil)))
			var view dto.PlaygroundCatalog
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &view) != nil {
				t.Fatalf("catalog %d: %s", rec.Code, rec.Body.String())
			}
			for _, entry := range view.Models {
				if entry.DeploymentID == dep.ID {
					if slices.Contains(entry.UnsupportedStreamOptions, playgroundContinuousUsageOption) != tc.restricted {
						t.Fatalf("%s: unsupported options %v", tc.image, entry.UnsupportedStreamOptions)
					}
					return
				}
			}
			t.Fatalf("missing deployment %d", dep.ID)
		})
	}
}
