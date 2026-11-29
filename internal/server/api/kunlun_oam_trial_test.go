package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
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
		model, spec string
		nodes, tp   int
	}{
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 2},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 4},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 1, 8},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 2},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 4},
		{"qwen3.8-27b", "bf16-vllm-kunlun-oam-parallel-trial", 2, 8},
		{"qwen3.8-flash-next", "bf16-vllm-kunlun-oam-tp8-mtp3", 1, 8},
		{"qwen3.8-flash-next", "bf16-vllm-kunlun-oam-tp8-mtp3", 2, 8},
	} {
		t.Run(fmt.Sprintf("%s/%dx%d", tc.model, tc.nodes, tc.tp/tc.nodes), func(t *testing.T) {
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
				for i := 0; i < tc.tp/tc.nodes; i++ {
					cards = append(cards, proto.GPUInfo{Index: i, UUID: fmt.Sprintf("%s-%d", node, i), Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30, Healthy: true})
				}
				if err := r.store.UpdateNodeStatus(node, proto.NodeStatus{Sys: proto.SysInfo{Hostname: node, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "kunlunxin", Framework: "xre"}, Network: testManagement(fmt.Sprintf("192.0.2.%d", 10+rank)), GPUs: cards}); err != nil {
					t.Fatal(err)
				}
			}
			req := map[string]any{"name": "oam-trial", "engine": "vllm", "target_vendor": "kunlunxin", "template_id": tpl.ID, "template_spec_source": "user", "template_spec_name": tc.spec, "nnodes": tc.nodes, "node_uuid": nodes[0], "node_uuids": nodes, "placement": map[string]int{"tp": tc.tp, "pp": 1}}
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
			if tc.model == "qwen3.8-flash-next" && tc.nodes == 2 {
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
