package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// Explicit TP and PP used to bypass the distributed placement trial on create.
func TestSingleOAMProfileAgainstTwoFixedNodes(t *testing.T) {
	r, req := oamTrial(t, "qwen3.8-27b", "bf16-vllm-kunlun-oam-qwen27-single-card", 2, 1, 2, 1, nil)
	nodes := req["node_uuids"].([]string)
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
