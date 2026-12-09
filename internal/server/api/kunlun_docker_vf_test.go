package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
)

func TestKunlunDockerVFImportAndDeploy(t *testing.T) {
	for _, gib := range []int{24, 48} {
		t.Run(fmt.Sprint(gib), func(t *testing.T) {
			r := newOfficialCatalogRun(t)
			if _, err := imagecatalog.SyncSeed(r.store); err != nil {
				t.Fatal(err)
			}
			var archive bytes.Buffer
			dir := os.DirFS("../../../build/inference-templates/kunlun-oam-docker-vf/catalog")
			if err := inferencecatalog.PackPackage(&archive, dir); err != nil {
				t.Fatal(err)
			}
			if rec := r.do("POST", "/api/v1/inference-templates/import", archive.Bytes()); rec.Code != 200 {
				t.Fatal(rec.Body.String())
			}
			spec := fmt.Sprintf("bf16-vllm-kunlun-oam-docker-vf%d", gib)
			if gib == 24 {
				spec += "-r2"
			}
			req := oamRankRequest(t, r, "qwen/qwen3-0.6b", spec, "user", 1, 1, 1, 1)
			node := req["node_uuid"].(string)
			sys := proto.SysInfo{Hostname: node, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "kunlunxin", Framework: "xre"}
			var cards []proto.GPUInfo
			for i := range 8 {
				cards = append(cards, proto.GPUInfo{Index: i, UUID: fmt.Sprintf("pf-%d", i), Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30, Healthy: i < 7})
			}
			cards[7].Ownership = accelerator.CardHeldElsewhere
			for i := 8; i < 8+96/gib; i++ {
				cards = append(cards, proto.GPUInfo{Index: i, UUID: fmt.Sprintf("vf-%d", i), Name: "P800 OAM VF", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: int64(gib) << 30, Healthy: true})
			}
			if err := r.store.UpdateNodeStatus(node, proto.NodeStatus{Sys: sys, GPUs: cards}); err != nil {
				t.Fatal(err)
			}
			req["placement"] = map[string]any{"tp": 1}
			unpinned, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			preview := r.do("POST", "/api/v1/evaluate", unpinned)
			var choices dto.EvaluateResponse
			if err := json.Unmarshal(preview.Body.Bytes(), &choices); err != nil || preview.Code != 200 || !choices.OK {
				t.Fatalf("mixed node before pinning a VF: %d %.2400s", preview.Code, preview.Body.String())
			}
			// The browser echoes the automatic preview's GPU list on create.
			// Card zero is a PF even when a VF was picked by the scheduler.
			if gib == 24 {
				req["placement_mode"] = "auto"
				delete(req, "node_uuid")
				delete(req, "node_uuids")
				body, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				preview := r.do("POST", "/api/v1/evaluate", body)
				var selection struct {
					SelectedNode *dto.PlacementNode `json:"selected_node"`
					Plan         struct {
						Plan struct {
							GPUs []int `json:"gpus"`
						} `json:"plan"`
					} `json:"plan"`
				}
				if err := json.Unmarshal(preview.Body.Bytes(), &selection); err != nil || preview.Code != 200 || selection.SelectedNode == nil || selection.SelectedNode.UUID != node || len(selection.Plan.Plan.GPUs) != 1 || selection.Plan.Plan.GPUs[0] < 8 {
					t.Fatalf("automatic preview: %d %.1800s", preview.Code, preview.Body.String())
				}
				req["node_uuid"] = node
				req["placement"] = map[string]any{"tp": 1, "gpus": selection.Plan.Plan.GPUs}
				body, err = json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				if result := r.do("POST", "/api/v1/deployments", body); result.Code != 201 {
					t.Fatalf("automatic create: %d %.1000s", result.Code, result.Body.String())
				}
				req["placement_mode"] = "manual"
			}
			for _, i := range []int{8, 9, 6} {
				req["placement"] = map[string]any{"gpus": []int{i}, "tp": 1}
				req["name"] = fmt.Sprintf("vf-%d", i)
				req["served_name"] = req["name"]
				body, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				result := r.do("POST", "/api/v1/evaluate", body)
				if i == 6 {
					if result.Code != 400 || !bytes.Contains(result.Body.Bytes(), []byte("no matching spec")) {
						t.Fatalf("whole-card preview: %d %s", result.Code, result.Body.String())
					}
					created := r.do("POST", "/api/v1/deployments", body)
					if created.Code != 400 || !bytes.Contains(created.Body.Bytes(), []byte("no matching spec")) {
						t.Fatalf("whole-card create: %d %s", created.Code, created.Body.String())
					}
					continue
				}
				var ev dto.EvaluateResponse
				if err := json.Unmarshal(result.Body.Bytes(), &ev); err != nil || result.Code != 200 || !ev.OK || len(ev.RankCommands) != 1 || len(ev.RankCommands[0].PreStartArgv) != 3 {
					t.Fatalf("preview: %d %.2200s", result.Code, result.Body.String())
				}
				contextMode, set := ev.RankCommands[0].Env["XPU_FORCE_SHARED_DEVICE_CONTEXT"]
				if (gib == 24 && contextMode != "0") || (gib == 48 && set) {
					t.Fatalf("%d GiB VF preview shared device context: %q (set=%t)", gib, contextMode, set)
				}
				if result := r.do("POST", "/api/v1/deployments", body); result.Code != 201 {
					t.Fatalf("create: %d %.1000s", result.Code, result.Body.String())
				}
			}
		})
	}
}
