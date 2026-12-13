package apps_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/menu"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv"
	fakehandler "gpuworks.ai/gpuworks/test/fake-engine/handler"
)

// orchestrationApp deploys and benchmarks models and reads the directory
// through the platform API.
const orchestrationApp = `name: orch
x-gpuworks:
  schema: 2
  title: {en: Orchestration, zh: 编排}
  description: {en: Chains steps, zh: 串联步骤}
services:
  web:
    image: example/orch:1
    command: ["orch", "--port", "${GPUWORKS_WEB_PORT:-8080}"]
    environment:
      PLATFORM_URL: ${GPUWORKS_PLATFORM_URL:-}
      PLATFORM_TOKEN: ${GPUWORKS_PLATFORM_TOKEN:-}
    x-gpuworks:
      web: {}
      platform: [deployments, benchmarks, read]
`

// The resident container of an app granted the inference side deploys a
// platform model through $GPUWORKS_PLATFORM_URL with nothing but the model
// (placed automatically, named after the instance), sees it become ready
// on the node's engine, finds it in the directory, benchmarks it through
// the gateway until the run is done with its best point, and stops and
// deletes it; another instance of the same app sees none of it.
//
//	go test ./internal/integrationtest/apps/ -run TestAppDeploysAndBenchmarksThroughThePlatform -v
func TestAppDeploysAndBenchmarksThroughThePlatform(t *testing.T) {
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("infer-1", testenv.WithGPUs(1, testenv.GPUSpec{Model: "A100", VRAMMB: 81920}))
	env.WaitNodeOnline(t, "infer-1")
	env.WaitNodeGPUs(t, "infer-1", 1)
	var mu sync.Mutex
	started := map[string]runtime.WorkloadSpec{}
	node.Driver.AfterRun(func(s runtime.WorkloadSpec) {
		mu.Lock()
		started[s.Name] = s
		mu.Unlock()
	})
	node.Driver.SetEngineHandler(func(inst testenv.EngineInstance) http.Handler {
		return fakehandler.New(fakehandler.Options{Model: inst.Model, ResponseText: "abcd", PromptTokens: 8, CompletionTokens: 4})
	})
	model, err := env.Store().UpsertModel(&store.Model{
		Source: "huggingface", SourceID: "org/tiny-chat", Revision: "main", Name: "tiny-chat",
		Arch: "Qwen3ForCausalLM", WeightBytes: 1 << 30, Operations: `[{"type":"openai.chat"}]`,
		Meta: `{"model_type":"qwen3","num_hidden_layers":1,"hidden_size":256,"num_attention_heads":8,"num_key_value_heads":8,"max_position_embeddings":2048}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	nodeRow, err := env.Store().NodeByUUID(node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Store().UpsertModelFile(&store.ModelFile{ModelID: model.ID, NodeID: nodeRow.ID, State: proto.MFPresent, Path: testenv.ModelDir(t, "tiny-chat")}); err != nil {
		t.Fatal(err)
	}
	api := env.API(t)
	body, _ := json.Marshal(importRequest(t, orchestrationApp, false))
	resp, err := api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	decode[dto.AppImportResult](t, resp, http.StatusCreated)
	instance := func(name string) (string, string) {
		t.Helper()
		resp, err := api.PostJSON("/api/v1/app-instances", []byte(`{"app":"orch","name":"`+name+`","node_uuid":"`+node.UUID+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		inst := decode[dto.AppInstance](t, resp, http.StatusCreated)
		env.Eventually(t, 30*time.Second, func() bool {
			resp, err := api.Get("/api/v1/app-instances/" + inst.ID)
			return err == nil && decode[dto.AppInstanceDetail](t, resp, http.StatusOK).State == proto.AppRunning
		})
		mu.Lock()
		defer mu.Unlock()
		e := started[proto.AppContainerPrefix+inst.ID].Env
		return e["PLATFORM_URL"], e["PLATFORM_TOKEN"]
	}
	url, token := instance("pipelines")
	call := func(url, token, method, path, payload string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, url+path, strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	status, raw := call(url, token, http.MethodPost, "/v1/deployments", `{"model_id":`+strconv.FormatUint(uint64(model.ID), 10)+`,"engine":"vllm","quick_params":{"max_model_len":256}}`)
	var dep dto.AppPlatformDeployment
	if status != http.StatusCreated || json.Unmarshal(raw, &dep) != nil || !strings.HasPrefix(dep.Name, "pipelines-m") || dep.GatewayModel != dep.Name || dep.CreatedVia != "app" {
		t.Fatalf("deploy: %d %s", status, raw)
	}
	path := "/v1/deployments/" + strconv.FormatUint(uint64(dep.ID), 10)
	env.Eventually(t, 60*time.Second, func() bool {
		status, raw := call(url, token, http.MethodGet, path, "")
		return status == http.StatusOK && json.Unmarshal(raw, &dep) == nil && dep.Ready
	})
	if dep.State != "running" || dep.ReadyReplicas != 1 {
		t.Fatalf("ready deployment = %+v", dep)
	}
	status, raw = call(url, token, http.MethodGet, "/v1/directory/deployments?q="+dep.Name, "")
	var deps dto.AppPlatformDirectory[dto.AppPlatformDirectoryDeployment]
	if status != http.StatusOK || json.Unmarshal(raw, &deps) != nil || len(deps.Items) != 1 || deps.Items[0].ID != dep.ID || !deps.Items[0].Ready {
		t.Fatalf("directory deployments: %d %s", status, raw)
	}
	status, raw = call(url, token, http.MethodGet, "/v1/directory/models?q=tiny-chat", "")
	var models dto.AppPlatformDirectory[dto.AppPlatformDirectoryModel]
	if status != http.StatusOK || json.Unmarshal(raw, &models) != nil || len(models.Items) != 1 || len(models.Items[0].Nodes) != 1 || models.Items[0].Nodes[0].UUID != node.UUID {
		t.Fatalf("directory models: %d %s", status, raw)
	}

	tokenizer := filepath.Join(t.TempDir(), "tokenizer.json")
	if err := os.WriteFile(tokenizer, []byte(`{"model":{"vocab":{"a":0,"b":1}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	status, raw = call(url, token, http.MethodPost, "/v1/benchmarks", `{"name":"perf","deployment_id":`+strconv.FormatUint(uint64(dep.ID), 10)+
		`,"tokenizer_ref":`+strconv.Quote(tokenizer)+`,"dataset":{"kind":"random","input_tokens":8,"output_tokens":4},"mode":"grid",`+
		`"search":{"concurrency":[1],"isl":[8],"osl":[4],"requests_per_point_multiplier":2},"allow_conflict":true}`)
	var run dto.AppPlatformBenchmark
	if status != http.StatusAccepted || json.Unmarshal(raw, &run) != nil || run.DeploymentID != dep.ID {
		t.Fatalf("benchmark: %d %s", status, raw)
	}
	runPath := "/v1/benchmarks/" + strconv.FormatUint(uint64(run.ID), 10)
	env.Eventually(t, 60*time.Second, func() bool {
		status, raw := call(url, token, http.MethodGet, runPath, "")
		return status == http.StatusOK && json.Unmarshal(raw, &run) == nil && (run.State == "done" || run.State == "failed")
	})
	if run.State != "done" || run.BestPoint == nil || run.BestPoint.Success != 2 || run.BestPoint.OutputTput <= 0 || run.Points != 1 {
		t.Fatalf("finished benchmark = %+v best %+v", run, run.BestPoint)
	}
	// The console addresses the API answers open pages the console has.
	if run.ConsolePath != "/evaluations/"+strconv.FormatUint(uint64(run.ID), 10) || !menu.KnownPath(run.ConsolePath, nil) || !menu.KnownPath(dep.ConsolePath, nil) {
		t.Fatalf("console paths: benchmark %q deployment %q", run.ConsolePath, dep.ConsolePath)
	}

	// Another instance of the same app sees none of it.
	otherURL, otherToken := instance("other")
	for _, p := range []string{path, runPath} {
		if status, raw := call(otherURL, otherToken, http.MethodGet, p, ""); status != http.StatusNotFound {
			t.Fatalf("another instance read %s: %d %s", p, status, raw)
		}
	}
	if status, raw := call(otherURL, otherToken, http.MethodGet, "/v1/deployments", ""); status != http.StatusOK || strings.Contains(string(raw), `"id":`) {
		t.Fatalf("another instance's list: %d %s", status, raw)
	}

	status, raw = call(url, token, http.MethodPost, path+"/stop", "")
	if status != http.StatusOK || json.Unmarshal(raw, &dep) != nil || dep.DesiredState != string(store.DeployStopped) {
		t.Fatalf("stop: %d %s", status, raw)
	}
	if status, raw := call(url, token, http.MethodDelete, path, ""); status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", status, raw)
	}
	env.Eventually(t, 60*time.Second, func() bool {
		status, _ := call(url, token, http.MethodGet, path, "")
		return status == http.StatusNotFound
	})
}
