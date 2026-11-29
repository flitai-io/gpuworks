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
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Import the same catalog that the operator uploads, then exercise both HTTP
// entry points. A follower that serves its own API cannot join a TP world.
func TestOAMTrialImportAndRanks(t *testing.T) {
	const base = "../../../build/inference-templates/"
	for _, tc := range []struct {
		model, spec   string
		nodes, tp, pp int
	}{
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 2, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 4, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 8, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 2, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 4, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 8, 1},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 1, 2},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 2, 2},
		{"qwen3.8-flash-next", "bf16-vllm-kunlun-oam-tp8-mtp3", 1, 8, 1},
		{"qwen3.8-flash-next", "bf16-vllm-kunlun-oam-tp8-mtp3", 2, 8, 1},
	} {
		t.Run(fmt.Sprintf("%s/n%d-tp%d-pp%d", tc.model, tc.nodes, tc.tp, tc.pp), func(t *testing.T) {
			r := newOfficialCatalogRun(t)
			if _, err := imagecatalog.SyncSeed(r.store); err != nil {
				t.Fatal(err)
			}
			root := base + "kunlun-oam-trial/catalog/"
			modelPath := "models/qwen/" + tc.model + "/model.yaml"
			source := root + modelPath
			if tc.model == "qwen3.8-flash-next" {
				root = base + "kunlun-flash-next-tp8/"
				source = root + "model.yaml.in"
			}
			manifest, err := os.ReadFile(root + "manifest.yaml")
			if err != nil {
				t.Fatal(err)
			}
			model, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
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
			tpl, err := r.store.InferenceModelByModelID("qwen/" + tc.model)
			if err != nil {
				t.Fatal(err)
			}
			nodes := []string{"oam-a", "oam-b"}[:tc.nodes]
			for rank, node := range nodes {
				if _, err := r.store.RegisterNode(node, store.HashToken("test"), node); err != nil {
					t.Fatal(err)
				}
				var cards []proto.GPUInfo
				for i := 0; i < tc.tp*tc.pp/tc.nodes; i++ {
					cards = append(cards, proto.GPUInfo{Index: i, UUID: fmt.Sprintf("%s-%d", node, i), Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30, Healthy: true})
				}
				if err := r.store.UpdateNodeStatus(node, proto.NodeStatus{Sys: proto.SysInfo{Hostname: node, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "kunlunxin", Framework: "xre"}, Network: testManagement(fmt.Sprintf("192.0.2.%d", 10+rank)), GPUs: cards}); err != nil {
					t.Fatal(err)
				}
			}
			req := map[string]any{"name": "oam-trial", "engine": "vllm", "target_vendor": "kunlunxin", "template_id": tpl.ID, "template_spec_source": "user", "template_spec_name": tc.spec, "nnodes": tc.nodes, "node_uuid": nodes[0], "node_uuids": nodes, "placement": map[string]int{"tp": tc.tp, "pp": tc.pp}}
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
				if tc.model == "qwen3.8-27b" {
					checkOAMParallelDefaults(t, cmd.Command)
				}
				if pp, ok := deploy.LaunchFlag(cmd.Command, "--pipeline-parallel-size"); (ok && pp != strconv.Itoa(tc.pp)) || (!ok && tc.pp != 1) {
					t.Fatalf("rank %d: PP flag %q, want PP%d", rank, pp, tc.pp)
				}
				if tc.nodes == 2 {
					for k, w := range map[string]string{"--node-rank": strconv.Itoa(rank), "--nnodes": "2", "--master-addr": "192.0.2.10"} {
						if v, _ := deploy.LaunchFlag(cmd.Command, k); v != w {
							t.Fatalf("%s=%s want %s", k, v, w)
						}
					}
					if cmd.Env["VLLM_HOST_IP"] != fmt.Sprintf("192.0.2.%d", 10+rank) {
						t.Fatalf("rank %d host=%s", rank, cmd.Env["VLLM_HOST_IP"])
					}
				}
			}
			if tc.nodes == 2 && tc.tp == 8 {
				req["extra_args"] = "--tensor-parallel-size 4 --pipeline-parallel-size 2"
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

func checkOAMParallelDefaults(t *testing.T, args []string) {
	t.Helper()
	for key, want := range map[string]string{"--max-model-len": "auto", "--dtype": "float16", "--gpu-memory-utilization": "0.7"} {
		if actual, _ := deploy.LaunchFlag(args, key); actual != want {
			t.Errorf("%s=%q, want %q", key, actual, want)
		}
	}
	for _, key := range []string{"--enforce-eager", "--max-num-seqs", "--max-num-batched-tokens", "--no-enable-prefix-caching", "--speculative-config"} {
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
