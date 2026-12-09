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
			req := oamRankRequest(t, r, "qwen/qwen3-0.6b", spec, "user", 1, 1, 1, 1)
			node := req["node_uuid"].(string)
			sys := proto.SysInfo{Hostname: node, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "kunlunxin", Framework: "xre"}
			cards := []proto.GPUInfo{{Index: 0, UUID: "pf", Name: "P800 OAM", Ownership: accelerator.CardHeldElsewhere, Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30}}
			for i := 1; i <= 96/gib; i++ {
				cards = append(cards, proto.GPUInfo{Index: i, UUID: fmt.Sprintf("vf-%d", i), Name: "P800 OAM VF", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: int64(gib) << 30, Healthy: true})
			}
			if err := r.store.UpdateNodeStatus(node, proto.NodeStatus{Sys: sys, GPUs: cards}); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= 2; i++ {
				req["placement"] = map[string]any{"gpus": []int{i}, "tp": 1}
				req["name"] = fmt.Sprintf("vf-%d", i)
				req["served_name"] = req["name"]
				body, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				result := r.do("POST", "/api/v1/evaluate", body)
				var ev dto.EvaluateResponse
				if err := json.Unmarshal(result.Body.Bytes(), &ev); err != nil || result.Code != 200 || !ev.OK || len(ev.RankCommands) != 1 || len(ev.RankCommands[0].PreStartArgv) != 3 {
					t.Fatalf("preview: %d %.2200s", result.Code, result.Body.String())
				}
				if result := r.do("POST", "/api/v1/deployments", body); result.Code != 201 {
					t.Fatalf("create: %d %.1000s", result.Code, result.Body.String())
				}
			}
		})
	}
}
