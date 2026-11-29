package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Explicit TP and PP used to bypass the distributed placement trial on create.
func TestSingleOAMProfileAgainstTwoFixedNodes(t *testing.T) {
	r := newOfficialCatalogRun(t)
	if _, err := imagecatalog.SyncSeed(r.store); err != nil {
		t.Fatal(err)
	}
	tpl, err := r.store.InferenceModelByModelID("qwen/qwen3.8-27b")
	if err != nil {
		t.Fatal(err)
	}
	nodes := []string{"oam-a", "oam-b"}
	for i, node := range nodes {
		if _, err := r.store.RegisterNode(node, store.HashToken("test"), node); err != nil {
			t.Fatal(err)
		}
		card := proto.GPUInfo{Index: 0, UUID: node + "-card", Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30, Healthy: true}
		if err := r.store.UpdateNodeStatus(node, proto.NodeStatus{Sys: proto.SysInfo{Hostname: node, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "kunlunxin", Framework: "xre"}, Network: kunlunRankInventory(i), GPUs: []proto.GPUInfo{card}}); err != nil {
			t.Fatal(err)
		}
	}
	attachKunlunNetwork(t, r.store, nodes...)
	req := map[string]any{"name": "single-card", "engine": "vllm", "target_vendor": "kunlunxin", "template_id": tpl.ID, "template_spec_source": "upstream", "template_spec_name": "bf16-vllm-kunlun-p800-xre502146", "nnodes": 2, "node_uuid": nodes[0], "node_uuids": nodes, "placement": map[string]int{"tp": 2, "pp": 1}}
	for _, distributed := range []bool{true, false} {
		if !distributed {
			req["nnodes"] = 1
			req["node_uuids"] = nodes[:1]
			req["placement"] = map[string]int{"tp": 1, "pp": 1}
			req["extra_args"] = "--nnodes 2"
		}
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		rec := r.do("POST", "/api/v1/evaluate", body)
		var ev dto.EvaluateResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &ev); err != nil || rec.Code != http.StatusOK || ev.OK {
			t.Fatalf("evaluate=%d %.500s", rec.Code, rec.Body.String())
		}
		rec = r.do("POST", "/api/v1/deployments", body)
		code, _ := errorBody(t, rec.Body.String())
		if rec.Code != http.StatusBadRequest || (distributed && code != "DISTRIBUTED_PARALLELISM_UNAVAILABLE") {
			t.Fatalf("create=%d code=%s %.500s", rec.Code, code, rec.Body.String())
		}
		rows, err := r.store.ListDeployments()
		if err != nil || len(rows) != 0 {
			t.Fatalf("after refused create: %d deployments, error=%v", len(rows), err)
		}
	}
}
