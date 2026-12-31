package deploy

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// DSW header offsets and short payload from agent/modelscan/dsw_test.go.
// The companion has a different size on each rank. A whole-directory copy
// or the wrong source path cannot satisfy the mount assertions below.
func writeRankDirectory(t *testing.T, root string, rank, count int) {
	t.Helper()
	dir := filepath.Join(root, fmt.Sprintf("rank%d", rank))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 8192)
	copy(data, "DSGB10W1")
	binary.LittleEndian.PutUint32(data[8:], 2)
	binary.LittleEndian.PutUint32(data[12:], 4096)
	binary.LittleEndian.PutUint32(data[16:], uint32(rank))
	binary.LittleEndian.PutUint32(data[20:], uint32(count))
	binary.LittleEndian.PutUint64(data[56:], uint64(len(data)))
	copy(data[72:136], "ranked-local")
	if err := os.WriteFile(filepath.Join(dir, "part.dsw"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "aux.bin"), []byte(strings.Repeat("x", rank+1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readRankResource(t *testing.T, api *testenv.APIClient, path string, want int, dst any) {
	t.Helper()
	resp, err := api.Get("/api/v1/" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("GET %s: %d %s %v", path, resp.StatusCode, data, err)
	}
	if dst != nil {
		if err := json.Unmarshal(data, dst); err != nil {
			t.Fatal(err)
		}
	}
}

// Register before installing the template: existing local models must work
// without re-registration. No remote hub, engine or physical GPU is used.
func TestLocalRankDirectoryDeployment(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(fmt.Sprintf("%d-nodes", n), func(t *testing.T) { testLocalRankDirectory(t, n) })
	}
}

func testLocalRankDirectory(t *testing.T, n int) {
	const repo = "gpuworks/ranked-local"
	env := testenv.New(t)
	api := env.API(t)
	nodes := make([]*testenv.Node, n)
	ids := make([]string, n)
	runs := make([]chan runtime.WorkloadSpec, n)
	for i := range n {
		node := env.AddNode(fmt.Sprintf("rank-local-%d", i), testenv.WithGPUs(1, testenv.GPUSpec{Model: "A100", VRAMMB: 24576}), testenv.WithDriverName("docker"))
		runs[i] = make(chan runtime.WorkloadSpec, 2)
		node.Driver.AfterRun(func(spec runtime.WorkloadSpec) { captureWorkload(runs[i], spec) })
		nodes[i], ids[i] = node, node.UUID
		env.WaitNodeOnline(t, node.Name)
	}
	root := filepath.Join(nodes[0].StateDir(), "models", "ranked-local")
	for i := range n {
		writeRankDirectory(t, root, i, n)
	}
	reg := map[string]any{"node_uuid": ids[0], "path": root, "source_id": repo, "name": "ranked-local"}
	var preview struct {
		RankCount int `json:"rank_count"`
	}
	if err := json.Unmarshal(postAction(t, api, "/api/v1/models/local/preview", string(mustJSON(t, map[string]any{"node_uuid": ids[0], "path": root})), http.StatusOK), &preview); err != nil || preview.RankCount != n {
		t.Fatalf("preview %+v: %v", preview, err)
	}
	var model dto.Model
	if err := json.Unmarshal(postAction(t, api, "/api/v1/models/local", string(mustJSON(t, reg)), http.StatusCreated), &model); err != nil || model.ID == 0 {
		t.Fatalf("registration %+v: %v", model, err)
	}
	catalog := store.InferenceModel{ModelID: repo, Source: "upstream", Architecture: "Qwen3ForCausalLM", ContextLength: 4096, ModelConfig: `{"model_type":"qwen3","architectures":["Qwen3ForCausalLM"],"num_hidden_layers":1,"hidden_size":64,"num_attention_heads":2,"num_key_value_heads":1,"max_position_embeddings":4096}`, Specs: []store.InferenceSpecRow{{
		Name: "local-ranked", Engine: "vllm", Image: "gpuworks/fake-engine:test", Quantization: "bf16", WeightBytes: 1 << 20,
		WeightSources: `[{"provider":"modelscope","repo_id":"` + repo + `","revision":"main","subfolder":"rank${NODE_RANK}"}]`,
		GPUs:          `{"vendor":"nvidia"}`, Args: `["--max-model-len","512"]`,
	}}}
	if err := env.Store().ReconcileInferenceCatalog([]store.InferenceModel{catalog}); err != nil {
		t.Fatal(err)
	}
	template, err := env.Store().InferenceModelByModelID(repo)
	if err != nil {
		t.Fatal(err)
	}
	checkListing := func() {
		t.Helper()
		var choices dto.TemplateWeightModels
		readRankResource(t, api, fmt.Sprintf("inference-templates/weight-models?template_id=%d&spec_source=upstream&spec_name=local-ranked", template.ID), http.StatusOK, &choices)
		if len(choices.Models) != 1 || choices.Models[0].ID != model.ID || len(choices.Sources) != 1 || choices.Sources[0].ReuseModelID != 0 || choices.Sources[0].RegistrationSubfolder != "rank0" {
			t.Fatalf("choices: %+v", choices)
		}
		for _, suffix := range []string{"", "?page=1&page_size=10"} {
			var page dto.ModelPage
			readRankResource(t, api, "models"+suffix, http.StatusOK, &page)
			if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != model.ID || suffix != "" && page.Summary.Registered != 1 {
				t.Fatalf("list: %+v", page)
			}
		}
	}
	checkListing()
	body := string(mustJSON(t, map[string]any{"model_id": model.ID, "template_id": template.ID, "template_spec_name": "local-ranked", "template_spec_source": "upstream", "node_uuid": ids[0], "node_uuids": ids, "served_name": "local-ranked", "nnodes": n, "master_addr": "10.43.0.10", "master_port": 29501, "placement": map[string]any{"tp": 1, "pp": n}, "quick_params": map[string]any{}}))
	var assessment struct {
		OK      bool `json:"ok"`
		Skipped bool `json:"skipped"`
	}
	result := postAction(t, api, "/api/v1/evaluate", body, http.StatusOK)
	if err := json.Unmarshal(result, &assessment); err != nil || !assessment.OK || assessment.Skipped {
		t.Fatalf("evaluation: %s", result)
	}
	checkUnchanged := func() {
		t.Helper()
		if models, err := env.Store().ListModels(repo); err != nil || len(models) != 1 || models[0].ID != model.ID {
			t.Fatalf("unexpected registrations: %+v: %v", models, err)
		}
	}
	checkUnchanged()
	missing := filepath.Join(root, "rank1", "part.dsw")
	if err := os.Remove(missing); err != nil {
		t.Fatal(err)
	}
	refused := postAction(t, api, "/api/v1/deployments", body, http.StatusBadRequest)
	if !strings.Contains(string(refused), "LOCAL_RANK_WEIGHTS_INVALID") {
		t.Fatalf("missing shard: %s", refused)
	}
	checkUnchanged()
	writeRankDirectory(t, root, 1, n)
	var created dto.Deployment
	if err := json.Unmarshal(postAction(t, api, "/api/v1/deployments", body, http.StatusCreated), &created); err != nil || created.ModelID != model.ID {
		t.Fatalf("create model ID %d, want %d: %v", created.ModelID, model.ID, err)
	}
	dep, err := env.Store().GetDeployment(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	sel, err := deploy.DecodeCatalogSelection([]byte(dep.CatalogSelectionSnapshot))
	if err != nil || len(sel.RankWeights) != n || dep.ModelID == model.ID || sel.RankWeights[0].StoreModelID != dep.ModelID {
		t.Fatalf("snapshot: %+v %v", sel.RankWeights, err)
	}
	checkListing()
	var draft dto.DeploymentDraft
	readRankResource(t, api, fmt.Sprintf("deployments/%d/draft", dep.ID), http.StatusOK, &draft)
	if draft.Deployment.ModelID != model.ID {
		t.Errorf("draft model = %d, want %d", draft.Deployment.ModelID, model.ID)
	}
	// Wait for every simulated mount before checking the live reader list.
	workloads := make([]runtime.WorkloadSpec, n)
	for i := range n {
		workloads[i] = waitCapturedWorkload(t, runs[i], fmt.Sprintf("local rank %d", i))
	}
	for i, weight := range sel.RankWeights {
		readRankResource(t, api, fmt.Sprintf("models/%d", weight.StoreModelID), http.StatusNotFound, nil)
		work := workloads[i]
		target := fmt.Sprintf("/model/rank%d", i)
		if len(work.Mounts) < 1 || work.Mounts[0].Target != target || !work.Mounts[0].ReadOnly {
			t.Fatalf("rank %d mounts %+v", i, work.Mounts)
		}
		host := work.Mounts[0].Source
		if raw, err := os.ReadFile(filepath.Join(host, "part.dsw")); err != nil || len(raw) != 8192 || binary.LittleEndian.Uint32(raw[16:]) != uint32(i) {
			t.Errorf("wrong shard on rank %d: %v", i, err)
		}
		if aux, err := os.ReadFile(filepath.Join(host, "aux.bin")); err != nil || len(aux) != i+1 {
			t.Errorf("missing companion on rank %d: %v", i, err)
		}
		if i == 0 && host != filepath.Join(root, "rank0") {
			t.Errorf("rank zero path %s", host)
		}
		if i > 0 {
			row, e := env.Store().NodeByUUID(ids[i])
			if e != nil {
				t.Fatal(e)
			}
			f, e := env.Store().ModelFileByModelNode(weight.StoreModelID, row.ID)
			if e != nil || f.Acquisition != proto.ModelAcquirePeer || f.TransferredBytes == 0 {
				t.Fatalf("missing peer copy: %+v, %v", f, e)
			}
			var files dto.List[dto.StorageModelFile]
			readRankResource(t, api, fmt.Sprintf("storages/%d/model-files", f.StorageID), http.StatusOK, &files)
			if len(files.Items) != n {
				t.Fatalf("want one registration and %d copies: %+v", n-1, files.Items)
			}
			var source, peer *dto.StorageModelFile
			for j := range files.Items {
				item := &files.Items[j]
				if len(item.DeploymentIDs) != 1 || item.DeploymentIDs[0] != dep.ID {
					t.Fatalf("wrong readers for file %d: %v", item.ID, item.DeploymentIDs)
				}
				if item.ID == f.ID {
					peer = item
				}
				if item.ModelID == model.ID {
					source = item
				}
			}
			if source == nil || source.Path != root || source.LocalRootID != 0 ||
				peer == nil || peer.LocalRootID != model.ID || peer.ModelID != weight.StoreModelID {
				t.Fatalf("missing source or incorrect action ID: %+v", files.Items)
			}
			// A stale path must conflict. A correct confirmation must reach
			// the active-deployment check before any request to the agent.
			for _, tc := range []struct {
				node int
				path string
				want int
			}{{0, "stale", http.StatusNotFound}, {i, "stale", http.StatusConflict}, {i, peer.Path, http.StatusConflict}} {
				u := fmt.Sprintf("/api/v1/models/%d/nodes/%s?storage_id=%d&file_id=%d&expected_path=%s&expected_root=%s", weight.StoreModelID, ids[tc.node], f.StorageID, f.ID, url.QueryEscape(tc.path), url.QueryEscape(peer.DeleteRoot))
				req, err := http.NewRequest(http.MethodDelete, u, nil)
				if err != nil {
					t.Fatal(err)
				}
				res, err := api.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				response, err := io.ReadAll(res.Body)
				res.Body.Close()
				if err != nil || res.StatusCode != tc.want || (tc.path == peer.Path && !strings.Contains(string(response), "MODEL_IN_USE")) {
					t.Errorf("file deletion node %d: %d, want %d: %s %v", tc.node, res.StatusCode, tc.want, response, err)
				}
			}
			if _, e := env.Store().ModelFileByModelNode(model.ID, row.ID); e == nil {
				t.Errorf("whole directory copied to rank %d", i)
			}
		}
	}
	// The live contract follows edits to the visible registration. The
	// archived launch settings and the identity used for transfers stay put.
	for _, operation := range []string{"openai.chat", "openai.embeddings", ""} {
		ops := "[]"
		if operation != "" {
			ops = fmt.Sprintf(`[{"type":%q}]`, operation)
		}
		path := fmt.Sprintf("/api/v1/models/%d/inference-config", model.ID)
		req, err := http.NewRequest(http.MethodPatch, path, strings.NewReader(`{"operations":`+ops+`,"input_modalities":["text"]}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := api.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("config %s: HTTP %d", operation, res.StatusCode)
		}
		// The API fills the endpoint, encoding and mode. Every shard must
		// inherit that normalized contract, including an explicit clear.
		registered, err := env.Store().GetModel(model.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, weight := range sel.RankWeights {
			stored, err := env.Store().GetModel(weight.StoreModelID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Operations != registered.Operations || stored.InputModalities != registered.InputModalities {
				t.Fatalf("rank %d has a different config after setting %s", weight.Rank, ops)
			}
		}
		var live dto.Deployment
		readRankResource(t, api, fmt.Sprintf("deployments/%d", dep.ID), http.StatusOK, &live)
		if operation == "" {
			if len(live.Operations) != 0 {
				t.Errorf("stale operations after clearing: %+v", live.Operations)
			}
		} else if len(live.Operations) != 1 || live.Operations[0].Type != operation {
			t.Errorf("expected live %q: %+v", operation, live.Operations)
		}
	}
}
