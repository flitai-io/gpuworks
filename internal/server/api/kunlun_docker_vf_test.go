package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func packKunlunVFTemplate(t *testing.T, gib int) []byte {
	t.Helper()
	root := "../../../build/inference-templates/kunlun-oam-docker-vf/"
	if gib == 48 {
		root += "vf48/"
	}
	var archive bytes.Buffer
	if err := inferencecatalog.PackPackage(&archive, os.DirFS(root+"catalog")); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func TestKunlunDockerVFImportAndDeploy(t *testing.T) {
	for _, gib := range []int{24, 48} {
		t.Run(fmt.Sprint(gib), func(t *testing.T) {
			r := newOfficialCatalogRun(t)
			if _, err := imagecatalog.SyncSeed(r.store.ImageCatalogRepo()); err != nil {
				t.Fatal(err)
			}
			const modelID = "qwen/qwen3-0.6b"
			const vf24 = "bf16-vllm-kunlun-oam-docker-vf24-r3"
			readVF24 := func() store.InferenceSpecRow {
				t.Helper()
				model, err := r.store.InferenceModelByModelID(modelID)
				if err != nil {
					t.Fatal(err)
				}
				for _, spec := range model.Specs {
					if spec.Name == vf24 && spec.Source == "user" {
						return spec
					}
				}
				t.Fatal("missing VF24 spec")
				return store.InferenceSpecRow{}
			}
			var tuned store.InferenceSpecRow
			if gib == 48 {
				if rec := r.do("POST", "/api/v1/inference-templates/import", packKunlunVFTemplate(t, 24)); rec.Code != http.StatusOK {
					t.Fatalf("VF24 import: %d %s", rec.Code, rec.Body.String())
				}
				tuned = readVF24()
				tuned.Image = "example.test/site:vf24-tuned"
				if err := r.store.ImportUserInferenceCatalog([]store.InferenceModel{{ModelID: modelID, Specs: []store.InferenceSpecRow{tuned}}}, true); err != nil {
					t.Fatal(err)
				}
			}
			if rec := r.do("POST", "/api/v1/inference-templates/import", packKunlunVFTemplate(t, gib)); rec.Code != http.StatusOK {
				t.Fatalf("VF%d import: %d %s", gib, rec.Code, rec.Body.String())
			}
			if gib == 48 {
				preserved := readVF24()
				if preserved.ID != tuned.ID || preserved.Image != tuned.Image {
					t.Fatalf("manual VF48 import changed VF24: id=%d image=%q", preserved.ID, preserved.Image)
				}
			}
			spec := fmt.Sprintf("bf16-vllm-kunlun-oam-docker-vf%d-r3", gib)
			const node = "oam-vf"
			if _, err := r.store.RegisterNode(node, store.HashToken("test"), node); err != nil {
				t.Fatal(err)
			}
			tpl, err := r.store.InferenceModelByModelID(modelID)
			if err != nil {
				t.Fatal(err)
			}
			req := map[string]any{
				"name": "oam-trial", "engine": "vllm", "target_vendor": "kunlunxin",
				"template_id": tpl.ID, "template_spec_source": "user", "template_spec_name": spec,
				"nnodes": 1, "node_uuid": node, "node_uuids": []string{node},
			}
			sys := proto.SysInfo{Hostname: node, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "kunlunxin", Framework: "xre"}
			var cards []proto.GPUInfo
			for i := range 8 {
				cards = append(cards, proto.GPUInfo{Index: i, UUID: fmt.Sprintf("pf-%d", i), Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30, Healthy: i < 7})
			}
			cards[7].PCIeBDF = "0000:07:00.0"
			cards[7].Ownership = accelerator.CardHeldElsewhere
			for i := 8; i < 8+96/gib; i++ {
				cards = append(cards, proto.GPUInfo{Index: i, UUID: fmt.Sprintf("vf-%d", i), Name: "P800 OAM VF", PCIeBDF: fmt.Sprintf("0000:07:01.%d", i-8), PhysicalFunctionBDF: cards[7].PCIeBDF, Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: int64(gib) << 30, Healthy: true})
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
			checkCandidates := func(ev dto.EvaluateResponse) {
				t.Helper()
				if ev.GPUCandidates == nil {
					t.Fatal("missing card choices")
				}
				var rejected, offered bool
				for _, item := range ev.GPUCandidates.Items {
					switch item.Index {
					case 6:
						rejected = !item.Available && item.Reason != nil && item.Reason.Code == "chip_mismatch" && item.Note == nil
					case 8:
						offered = item.Available && item.Reason == nil
					}
				}
				if !rejected || !offered {
					t.Fatalf("VF template must exclude PF6 and offer VF8: %+v", ev.GPUCandidates.Items)
				}
			}
			checkCandidates(choices)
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
				if i == 8 {
					checkCandidates(ev)
				}
				if got := ev.RankCommands[0].Image; got != "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r3" {
					t.Fatalf("unexpected preview image %q", got)
				}
				contextMode, set := ev.RankCommands[0].Env["XPU_FORCE_SHARED_DEVICE_CONTEXT"]
				if !set || contextMode != "0" {
					t.Fatalf("%d GiB VF preview shared device context: %q (set=%t)", gib, contextMode, set)
				}
				if result := r.do("POST", "/api/v1/deployments", body); result.Code != 201 {
					t.Fatalf("create: %d %.1000s", result.Code, result.Body.String())
				}
			}
		})
	}
}
