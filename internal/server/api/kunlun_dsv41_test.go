package api

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestKunlunDSV41LocalTP8(t *testing.T) {
	const model = "DeepSeek-V4.1-Flash-1017-W4A8-INT4-Dynamic"
	var archive bytes.Buffer
	if err := inferencecatalog.PackPackage(&archive, os.DirFS("../../../build/inference-templates/kunlun-dsv41/catalog")); err != nil {
		t.Fatal(err)
	}
	r := newOfficialCatalogRun(t)
	if rec := r.do("POST", "/api/v1/inference-templates/import", archive.Bytes()); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	req := oamRankRequest(t, r, "baidu-aicapx/deepseek-v4.1-flash-1017-w4a8-int4-dynamic", "w4a8-sglang-kunlun-oam-tp8-dspark-512k", "user", 1, 8, 8, 1)
	m, err := r.store.UpsertModel(&store.Model{Source: "local", SourceID: model, Revision: "local", Name: model})
	if err != nil {
		t.Fatal(err)
	}
	node, err := r.store.NodeByUUID("oam-a")
	if err != nil {
		t.Fatal(err)
	}
	ref := store.FileRef{ModelID: m.ID, NodeID: node.ID, StorageID: r.store.DefaultLocalStorageID()}
	if _, err := r.store.RegisterModelFile(ref, "/models/"+model, 456<<30); err != nil {
		t.Fatal(err)
	}
	req["engine"] = "sglang"
	req["model_id"] = m.ID
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	rec := r.do("POST", "/api/v1/evaluate", body)
	var ev dto.EvaluateResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &ev) != nil || !ev.OK || len(ev.RankCommands) != 1 {
		t.Fatalf("preview %d errors=%+v %.1500s", rec.Code, ev.Errors, rec.Body.String())
	}
	rank := ev.RankCommands[0]
	if got := rank.Image; got != "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.49.0.0-sglang0.5.22-r1" {
		t.Fatalf("unexpected preview image %q", got)
	}
	if !slices.Contains(rank.Command, "/opt/gpuworks/dsv41/sglang") || !slices.Contains(rank.Command, "serve") || rank.Env["DSV4_ENGRAM_INT8"] != "1" || rank.Env["MODEL_PATH"] == "" {
		t.Fatalf("unexpected launch %+v", rank)
	}
	for flag, want := range map[string]string{"--tp": "8", "--model-path": rank.Env["MODEL_PATH"], "--context-length": "524288", "--speculative-algorithm": "DSPARK", "--swa-prefix-tails": "64", "--chunked-prefill-size": "16384"} {
		if got, _ := deploy.LaunchFlag(rank.Command, flag); got != want {
			t.Errorf("%s=%q want %q, command %v", flag, got, want, rank.Command)
		}
	}
	if rec := r.do("POST", "/api/v1/deployments", body); rec.Code != 201 {
		t.Fatalf("create %d: %.1300s", rec.Code, rec.Body.String())
	}
	req["name"] = "dsv41-invalid-tp4"
	req["placement"] = map[string]int{"tp": 4, "pp": 1}
	bad, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	rec = r.do("POST", "/api/v1/evaluate", bad)
	ev = dto.EvaluateResponse{}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &ev) != nil || ev.OK {
		t.Fatalf("TP4 preview %d: %.900s", rec.Code, rec.Body.String())
	}
	if rec := r.do("POST", "/api/v1/deployments", bad); rec.Code != 400 {
		t.Fatalf("TP4 create %d: %.800s", rec.Code, rec.Body.String())
	}
}
