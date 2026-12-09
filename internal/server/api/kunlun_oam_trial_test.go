package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Import the same catalog that the operator uploads, then exercise both HTTP
// entry points. A follower that serves its own API cannot join a TP world.
func TestOAMTrialImportAndRanks(t *testing.T) {

	for _, tc := range []struct {
		model, spec   string
		nodes, tp, pp int
	}{
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-single-host", 1, 2, 1},
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-single-host", 1, 4, 1},
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-single-host", 1, 8, 1},
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-two-host", 2, 2, 1},
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-two-host", 2, 4, 1},
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-two-host", 2, 8, 1},
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-two-host", 2, 1, 2},
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-two-host", 2, 2, 2},
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-two-host", 2, 4, 2},
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-two-host", 2, 8, 2},
		{"qwen4-35b-a3b", "fp8-vllm-kunlun-oam-qwen4-single-card", 1, 1, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 1, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 2, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 4, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 8, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 2, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 4, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 8, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 1, 2},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 2, 2},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 4, 2},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 8, 2},
		{"qwen3.8-flash-next", "bf16-vllm-kunlun-oam-tp8-mtp3", 1, 8, 1},
		{"qwen3.8-flash-next", "bf16-vllm-kunlun-oam-tp8-mtp3", 2, 8, 1},
	} {
		t.Run(fmt.Sprintf("%s/n%d-tp%d-pp%d", tc.model, tc.nodes, tc.tp, tc.pp), func(t *testing.T) {
			r, req := oamTrial(t, tc.model, tc.spec, tc.nodes, tc.tp*tc.pp/tc.nodes, tc.tp, tc.pp, nil)
			body, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			rec := r.do("POST", "/api/v1/evaluate", body)
			var ev dto.EvaluateResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &ev); err != nil || rec.Code != 200 || !ev.OK || len(ev.RankCommands) != tc.nodes {
				t.Fatalf("evaluate %d errors=%+v ranks=%d %.900s", rec.Code, ev.Errors, len(ev.RankCommands), rec.Body.String())
			}
			for rank, cmd := range ev.RankCommands {
				val, _ := deploy.LaunchFlag(cmd.Command, "--tensor-parallel-size")
				if val != strconv.Itoa(tc.tp) || cmd.Headless != (rank != 0) {
					t.Fatalf("rank %d: %+v", rank, cmd)
				}
				if slices.Contains(cmd.Command, "--enforce-eager") {
					t.Fatalf("rank %d unexpectedly forces eager execution", rank)
				}
				if tc.model == "qwen4-35b-a3b" {
					if v, _ := deploy.LaunchFlag(cmd.Command, "--max-model-len"); v != "auto" {
						t.Fatalf("rank %d context limit: %q", rank, cmd.Command)
					}
				}
				if tc.model == "qwen3.8-27b" {
					checkOAMParallelDefaults(t, cmd.Command)
					if len(cmd.PreStartArgv) != 0 || cmd.PreStartScript != "" {
						t.Errorf("rank %d should start the engine directly", rank)
					}
				}
				if pp, ok := deploy.LaunchFlag(cmd.Command, "--pipeline-parallel-size"); (ok && pp != strconv.Itoa(tc.pp)) || (!ok && tc.pp != 1) {
					t.Fatalf("rank %d: PP flag %q, want PP%d", rank, pp, tc.pp)
				}
				if tc.nodes == 2 {
					for k, w := range map[string]string{"--node-rank": strconv.Itoa(rank), "--nnodes": "2", "--master-addr": "198.51.100.10"} {
						if v, _ := deploy.LaunchFlag(cmd.Command, k); v != w {
							t.Fatalf("%s=%s want %s", k, v, w)
						}
					}
					if cmd.Env["BKCL_RDMA_NICS"] != fmt.Sprintf("rdma%d", rank) {
						t.Fatalf("rank %d NICs: %v", rank, cmd.Env)
					}
					if cmd.Env["VLLM_HOST_IP"] != fmt.Sprintf("198.51.100.%d", 10+rank) {
						t.Fatalf("rank %d host=%s", rank, cmd.Env["VLLM_HOST_IP"])
					}
				}
			}
			if (tc.nodes == 2 && tc.tp == 8 && tc.pp == 1) || (tc.nodes == 1 && tc.tp == 2) {
				req["extra_args"] = "--tensor-parallel-size 4 --pipeline-parallel-size 2"
				if tc.nodes == 1 {
					req["extra_args"] = "--tensor_parallel_size=4 --pipeline_parallel_size=2"
				}
				bad, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				rec := r.do("POST", "/api/v1/evaluate", bad)
				var reject dto.EvaluateResponse
				if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &reject) != nil || reject.OK {
					t.Fatalf("incompatible override evaluate %d %.600s", rec.Code, rec.Body.String())
				}
				if rec := r.do("POST", "/api/v1/deployments", bad); rec.Code != 400 {
					t.Fatalf("incompatible override create %d %.600s", rec.Code, rec.Body.String())
				}
			}
			if rec := r.do("POST", "/api/v1/deployments", body); rec.Code != 201 {
				t.Fatalf("create %d %.900s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestOAMTrialRejectsUnsupportedCardCounts(t *testing.T) {
	for _, model := range []struct{ id, single, dual string }{
		{"qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-single-host", "bf16-vllm-kunlun-oam-qwen06-two-host"},
		{"qwen4-35b-a3b", "fp8-vllm-kunlun-oam-qwen4-single-card", "fp8-vllm-kunlun-oam-qwen4-single-card"},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", "bf16-vllm-kunlun-oam-parallel-trial"},
	} {
		type shape struct{ nodes, cards, tp, pp int }
		shapes := []shape{{1, 3, 1, 3}, {2, 3, 2, 3}, {2, 8, 16, 1}}
		if model.id == "qwen4-35b-a3b" {
			shapes = append(shapes, shape{1, 2, 2, 1}, shape{1, 2, 1, 2}, shape{2, 1, 1, 2})
		}
		for _, tc := range shapes {
			t.Run(fmt.Sprintf("%s/n%d-tp%d-pp%d", model.id, tc.nodes, tc.tp, tc.pp), func(t *testing.T) {
				spec := model.single
				if tc.nodes == 2 {
					spec = model.dual
				}
				r, req := oamTrial(t, model.id, spec, tc.nodes, tc.cards, tc.tp, tc.pp, nil)
				body, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				rec := r.do("POST", "/api/v1/evaluate", body)
				var result dto.EvaluateResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != 200 || result.OK {
					t.Fatalf("preview %d %.900s", rec.Code, rec.Body.String())
				}
				if rec := r.do("POST", "/api/v1/deployments", body); rec.Code != 400 {
					t.Fatalf("create %d %.900s", rec.Code, rec.Body.String())
				}
				if deps, err := r.store.ListDeployments(); err != nil || len(deps) != 0 {
					t.Fatalf("refused request saved %d deployments, err=%v", len(deps), err)
				}
			})
		}
	}
}

// A previous user import may coexist with the built-in field trial. Selecting the
// built-in by source and ID must yield the safe limit on every participating rank.
func TestOAMBuiltInDebugProfile(t *testing.T) {
	for _, tc := range []struct{ nodes, cards, tp, pp int }{{1, 2, 2, 1}, {2, 2, 4, 1}, {2, 8, 8, 2}} {
		t.Run(fmt.Sprintf("n%d-tp%d-pp%d", tc.nodes, tc.tp, tc.pp), func(t *testing.T) {
			r, req := oamTrial(t, "qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", tc.nodes, tc.cards, tc.tp, tc.pp, nil)
			req["template_spec_source"] = "upstream"
			req["template_spec_name"] = "bf16-vllm-kunlun-oam-parallel-debug32"
			body, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			rec := r.do("POST", "/api/v1/evaluate", body)
			var result dto.EvaluateResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != 200 || !result.OK || len(result.RankCommands) != tc.nodes {
				t.Fatalf("evaluate %d %.900s", rec.Code, rec.Body.String())
			}
			for _, rank := range result.RankCommands {
				checkOAMParallelDefaults(t, rank.Command)
			}
			if rec := r.do("POST", "/api/v1/deployments", body); rec.Code != 201 {
				t.Fatalf("create %d %.900s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestOAMDistributedRoleOverrides(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		pp          int
	}{
		{"same_rank", "--node_rank=0", 1},
		{"no_serving_rank", "--headless", 1},
		{"partial_placement", "--tensor-parallel-size 1 --pipeline-parallel-size 4", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, req := oamTrial(t, "qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 2, 4, tc.pp, nil)
			placement := map[string]any{"gpus": []int{0, 1}, "tp": 4}
			if tc.pp > 0 {
				placement["pp"] = tc.pp
			}
			req["placement"] = placement
			req["extra_args"] = tc.extra
			body, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			reply := r.do("POST", "/api/v1/evaluate", body)
			var preview dto.EvaluateResponse
			if reply.Code != 200 || json.Unmarshal(reply.Body.Bytes(), &preview) != nil || preview.OK {
				t.Fatalf("preview %d %.500s", reply.Code, reply.Body.String())
			}
			if rec := r.do("POST", "/api/v1/deployments", body); rec.Code != 400 {
				t.Fatalf("create %d %.500s", rec.Code, rec.Body.String())
			}
			items, err := r.store.ListDeployments()
			if err != nil || len(items) != 0 {
				t.Fatalf("deployments=%d err=%v", len(items), err)
			}
		})
	}
}

func checkOAMParallelDefaults(t *testing.T, args []string) {
	t.Helper()
	for key, want := range map[string]string{"--max-num-seqs": "32", "--max-model-len": "auto", "--dtype": "float16", "--gpu-memory-utilization": "0.7"} {
		if actual, _ := deploy.LaunchFlag(args, key); actual != want {
			t.Errorf("%s=%q, want %q", key, actual, want)
		}
	}
	for _, key := range []string{"--enforce-eager", "--max-num-batched-tokens", "--no-enable-prefix-caching", "--speculative-config"} {
		if slices.Contains(args, key) {
			t.Errorf("unexpected rank argument %s", key)
		}
	}
	config, _ := deploy.LaunchFlag(args, "--compilation-config")
	var graph struct {
		Mode   string   `json:"cudagraph_mode"`
		Sizes  []int    `json:"cudagraph_capture_sizes"`
		Splits []string `json:"splitting_ops"`
	}
	if json.Unmarshal([]byte(config), &graph) != nil || graph.Mode != "PIECEWISE" || !slices.Equal(graph.Sizes, []int{1}) || !slices.Contains(graph.Splits, "vllm::gdn_attention_core_xpu") || !slices.Contains(graph.Splits, "vllm::unified_kv_cache_update") {
		t.Errorf("unexpected compiled graph %q", config)
	}
	if !slices.Contains(args, "--enable-prefix-caching") || !slices.Contains(args, "--language-model-only") {
		t.Errorf("unexpected text/cache settings in %q", args)
	}
}

func oamTrial(t *testing.T, modelID, spec string, hosts, cardsPerNode, tp, pp int, edit func([]byte) []byte) (*officialCatalogRun, map[string]any) {
	t.Helper()
	const base = "../../../build/inference-templates/"
	r := newOfficialCatalogRun(t)
	if _, err := imagecatalog.SyncSeed(r.store); err != nil {
		t.Fatal(err)
	}
	root := base + "kunlun-oam-trial/catalog/"
	if modelID == "qwen3-0.6b" {
		root = base + "kunlun-oam-qwen06/catalog/"
	}
	modelPath := "models/qwen/" + modelID + "/model.yaml"
	source := root + modelPath
	if modelID == "qwen3.8-flash-next" {
		root = base + "kunlun-flash-next-tp8/"
		source = root + "model.yaml.in"
	}
	if modelID == "qwen4-35b-a3b" {
		root = base + "kunlun-qwen4-oam/catalog/"
		source = root + modelPath
	}
	manifest, err := os.ReadFile(root + "manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	model, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		model = edit(model)
	}
	image := "registry.example/site/qwen@sha256:" + strings.Repeat("b", 64)
	files := fstest.MapFS{"manifest.yaml": {Data: manifest}, modelPath: {Data: bytes.ReplaceAll(model, []byte("@RUNNER@"), []byte(image))}}
	var archive bytes.Buffer
	if err := inferencecatalog.PackPackage(&archive, files); err != nil {
		t.Fatal(err)
	}
	if rec := r.do("POST", "/api/v1/inference-templates/import", archive.Bytes()); rec.Code != 200 {
		t.Fatalf("import %d %.900s", rec.Code, rec.Body.String())
	}
	sourceName := "user"
	if modelID == "qwen4-35b-a3b" {
		sourceName = "upstream"
	}
	return r, oamRankRequest(t, r, "qwen/"+modelID, spec, sourceName, hosts, cardsPerNode, tp, pp)
}

func oamRankRequest(t *testing.T, r *officialCatalogRun, modelID, spec, sourceName string, hosts, cardsPerNode, tp, pp int) map[string]any {
	t.Helper()
	tpl, err := r.store.InferenceModelByModelID(modelID)
	if err != nil {
		t.Fatal(err)
	}
	nodes := []string{"oam-a", "oam-b"}[:hosts]
	for rank, node := range nodes {
		if _, err := r.store.RegisterNode(node, store.HashToken("test"), node); err != nil {
			t.Fatal(err)
		}
		var cards []proto.GPUInfo
		for i := 0; i < cardsPerNode; i++ {
			cards = append(cards, proto.GPUInfo{Index: i, UUID: fmt.Sprintf("%s-%d", node, i), Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30, Healthy: true})
		}
		if err := r.store.UpdateNodeStatus(node, proto.NodeStatus{Sys: proto.SysInfo{Hostname: node, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "kunlunxin", Framework: "xre"}, Network: kunlunRankInventory(rank), GPUs: cards}); err != nil {
			t.Fatal(err)
		}
	}
	if hosts == 2 {
		attachKunlunNetwork(t, r.store, nodes...)
	}
	req := map[string]any{"name": "oam-trial", "engine": "vllm", "target_vendor": "kunlunxin", "template_id": tpl.ID, "template_spec_source": sourceName, "template_spec_name": spec, "nnodes": hosts, "node_uuid": nodes[0], "node_uuids": nodes, "placement": map[string]int{"tp": tp, "pp": pp}}
	return req
}

func TestOAMSingleHostGuardWithUnknownWeights(t *testing.T) {
	for _, weight := range []string{"55586114863", "0"} {
		t.Run(weight, func(t *testing.T) {
			r, req := oamTrial(t, "qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 4, 8, 1, func(src []byte) []byte {
				src = bytes.Replace(src, []byte("weight_bytes: 55586114863"), []byte("weight_bytes: "+weight), 1)
				return bytes.Replace(src, []byte("if gpu.nnodes == 2:"), []byte("if gpu.nnodes != 1: return reject('single host only')\n          if gpu.nnodes == 2:"), 1)
			})
			body, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			rec := r.do("POST", "/api/v1/evaluate", body)
			var preview dto.EvaluateResponse
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &preview) != nil || preview.OK {
				t.Fatalf("preview %d %.700s", rec.Code, rec.Body.String())
			}
			rec = r.do("POST", "/api/v1/deployments", body)
			code, _ := errorBody(t, rec.Body.String())
			if rec.Code != 400 || code != "DISTRIBUTED_PARALLELISM_UNAVAILABLE" {
				t.Fatalf("create %d %.700s", rec.Code, rec.Body.String())
			}
			if deps, err := r.store.ListDeployments(); err != nil || len(deps) != 0 {
				t.Fatalf("saved %d deployments, err=%v", len(deps), err)
			}
			// On the same spec the first host's four cards form a valid TP4.
			req["nnodes"] = 1
			req["node_uuids"] = []string{"oam-a"}
			req["placement"] = map[string]int{"tp": 4, "pp": 1}
			one, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			if good := r.do("POST", "/api/v1/deployments", one); good.Code != 201 {
				t.Fatalf("valid single host %d %.700s", good.Code, good.Body.String())
			}

		})
	}
}

func TestOAMTrialRejectsWorkerWithoutRDMAPort(t *testing.T) {
	r, req := oamTrial(t, "qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 1, 2, 1, nil)
	inv := kunlunRankInventory(1)
	inv.RDMAPorts = nil
	node := "oam-b"
	if err := r.store.UpdateNodeStatus(node, proto.NodeStatus{Sys: proto.SysInfo{Hostname: node, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "kunlunxin", Framework: "xre"}, Network: inv, GPUs: []proto.GPUInfo{{Index: 0, UUID: node + "-0", Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30, Healthy: true}}}); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	rec := r.do("POST", "/api/v1/evaluate", body)
	var preview dto.EvaluateResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &preview) != nil || preview.OK {
		t.Fatalf("preview %d %.700s", rec.Code, rec.Body.String())
	}
	rec = r.do("POST", "/api/v1/deployments", body)
	code, params := errorBody(t, rec.Body.String())
	if rec.Code != 400 || code != "COMPUTE_NETWORK_RESOURCE" || params["node"] != node || params["resource"] != "BKCL_RDMA_NICS" {
		t.Fatalf("create %d %.700s", rec.Code, rec.Body.String())
	}
	if deps, err := r.store.ListDeployments(); err != nil || len(deps) != 0 {
		t.Fatalf("saved %d deployments, err=%v", len(deps), err)
	}
}

func TestOAMTrialSingleHostAutomaticTP(t *testing.T) {
	for _, mode := range []string{"auto", "selected"} {
		t.Run(mode, func(t *testing.T) {
			r, req := oamTrial(t, "qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 2, 2, 1, nil)
			req["name"] = mode
			req["served_name"] = mode
			delete(req, "placement")
			if mode == "selected" {
				req["placement"] = map[string]any{"gpus": []int{0, 1}}
			}
			b, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			preview := r.do("POST", "/api/v1/evaluate", b)
			var v dto.EvaluateResponse
			if err := json.Unmarshal(preview.Body.Bytes(), &v); err != nil || !v.OK || len(v.RankCommands) != 1 {
				t.Fatalf("%s: %d %.800s", mode, preview.Code, preview.Body.String())
			}
			if tp, _ := deploy.LaunchFlag(v.RankCommands[0].Command, "--tensor-parallel-size"); tp != "2" {
				t.Fatalf("%s TP=%s", mode, tp)
			}
			if c := r.do("POST", "/api/v1/deployments", b); c.Code != 201 {
				t.Fatalf("%s create=%d %.600s", mode, c.Code, c.Body.String())
			}
		})
	}
}

func TestOAMEditChecksEveryRankBeforeSave(t *testing.T) {
	r, req := oamTrial(t, "qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 2, 4, 1, nil)
	body := []byte(jsonOf(t, req))
	reply := r.do("POST", "/api/v1/deployments", body)
	if reply.Code != 201 {
		t.Fatal(reply.Body.String())
	}
	rows, err := r.store.ListDeployments()
	if err != nil || len(rows) != 1 {
		t.Fatalf("deployments %d: %v", len(rows), err)
	}
	before := rows[0]
	h := &apiHandlers{d: r.deps}
	draft, _ := getDraft(t, h, before.ID)
	edit := dto.DeploymentEditRequest{BaseRevision: draft.Revision, Deployment: draft.Deployment}
	edit.Deployment.ExtraArgs += " --headless"
	for _, dry := range []bool{true, false} {
		code, msg := putEdit(t, h, before.ID, edit, dry)
		if code != 400 || !strings.Contains(msg, "--headless") {
			t.Fatalf("dry=%v: %d %s", dry, code, msg)
		}
	}
	after, err := r.store.GetDeployment(before.ID)
	if err != nil || after.ExtraArgs != before.ExtraArgs || after.Placement != before.Placement {
		t.Fatalf("rejected edit changed deployment: %v", err)
	}
	edit.Deployment.ExtraArgs = draft.Deployment.ExtraArgs + " --disable-log-requests"
	if code, msg := putEdit(t, h, before.ID, edit, true); code != 200 {
		t.Fatalf("valid edit: %d %s", code, msg)
	}
}

func TestOAMWrongCardCountOffersDockerLayouts(t *testing.T) {
	r, req := oamTrial(t, "qwen3-0.6b", "bf16-vllm-kunlun-oam-qwen06-single-host", 1, 8, 3, 1, nil)
	req["placement"] = map[string]any{"gpus": []int{0, 1, 2}}
	body := []byte(jsonOf(t, req))
	reply := r.do("POST", "/api/v1/evaluate", body)
	var result dto.EvaluateResponse
	if err := json.Unmarshal(reply.Body.Bytes(), &result); err != nil || reply.Code != 200 || result.OK {
		t.Fatalf("evaluate %d %s", reply.Code, reply.Body)
	}
	for _, e := range result.Errors {
		if e.Field == "placement.gpus" && e.Code == messages.ErrorPlacementGPUCountRejected && fmt.Sprint(e.Params["accepted"]) == "[2 4 8]" {
			return
		}
	}
	t.Fatalf("missing card-count choices: plan=%+v errors=%+v", result.Plan, result.Errors)
}

func TestOAMTrialRejectsGlobalRailMissingOnFollower(t *testing.T) {
	r, req := oamTrial(t, "qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 2, 4, 1, nil)
	req["container_overrides"] = map[string]any{"env": map[string]string{"BKCL_RDMA_NICS": "rdma0,rdma0"}}
	body := []byte(jsonOf(t, req))
	for _, path := range []string{"/api/v1/evaluate", "/api/v1/deployments"} {
		reply := r.do("POST", path, body)
		if !strings.Contains(reply.Body.String(), "BKCL_RDMA_NICS") || !strings.Contains(reply.Body.String(), "rdma1") {
			t.Fatalf("%s %d %.2000s", path, reply.Code, reply.Body)
		}
		if path == "/api/v1/evaluate" {
			var ev dto.EvaluateResponse
			if json.Unmarshal(reply.Body.Bytes(), &ev) != nil || reply.Code != 200 || ev.OK {
				t.Fatal(reply.Body)
			}
		} else if reply.Code != 400 {
			t.Fatal(reply.Body)
		}
	}
}

// A site may re-import its old pipeline profile even after an upgrade.
func TestOAMQwen4R2RefusesImportedPipeline(t *testing.T) {
	const name = "site-qwen4-old-pipeline"
	for _, tc := range []struct{ image, weight string }{
		{"mirror.example/engine@sha256:9a4bc028df50a8e65ab74f6bc58cc77b69c32ec5537a052e4217d91d9b528aa0", "0"},
		{"mirror.example/renamed:field", "60183664954"},
	} {
		t.Run(tc.image, func(t *testing.T) {
			r, req := oamTrial(t, "qwen4-35b-a3b", name, 1, 2, 1, 2, func(src []byte) []byte {
				src = bytes.ReplaceAll(src, []byte("swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r2"), []byte(tc.image))
				if tc.weight == "0" {
					// This site only retained the manifest digest.
					src = bytes.ReplaceAll(src, []byte("GPUWORKS_QWEN4_BLOCK_FP16: '1'"), []byte("UNRELATED_ENV: '1'"))
				}
				src = bytes.ReplaceAll(src, []byte("weight_bytes: 60183664954"), []byte("weight_bytes: "+tc.weight))
				src = bytes.Replace(src, []byte("fp8-vllm-kunlun-oam-qwen4-single-card"), []byte(name), 1)
				return bytes.Replace(src, []byte("cards != 1 or gpu.pipeline_parallel != 1"), []byte("cards != 2 or gpu.pipeline_parallel != 2"), 1)
			})
			req["template_spec_source"] = "user"
			body, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			rec := r.do("POST", "/api/v1/evaluate", body)
			var result dto.EvaluateResponse
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.OK || len(result.Errors) != 1 || result.Errors[0].Code != messages.ErrorKunlunPLEParallelism || result.Errors[0].Params["pp"] != float64(2) || result.Errors[0].Params["tp"] != float64(1) {
				t.Fatalf("preview %d: %s", rec.Code, rec.Body.String())
			}
			rec = r.do("POST", "/api/v1/deployments", body)
			code, params := errorBody(t, rec.Body.String())
			if rec.Code != 400 || code != messages.ErrorKunlunPLEParallelism || params["tp"] != float64(1) || params["pp"] != float64(2) {
				t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
			}
			if deps, err := r.store.ListDeployments(); err != nil || len(deps) != 0 {
				t.Fatalf("saved %d deployments: %v", len(deps), err)
			}
		})
	}
}
