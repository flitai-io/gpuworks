package api

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestOAMFlashTwoHostRankCommands(t *testing.T) {
	var archive bytes.Buffer
	if err := inferencecatalog.PackPackage(&archive, os.DirFS("../../../build/inference-templates/kunlun-oam-flash-256k/catalog")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ model, spec string }{
		{"qwen/qwen3.8-flash-next", "kunlun-oam-tp8-dense-mtp3-256k-two-host"},
		{"zai-org/glm-5.3-flash", "kunlun-oam-tp8-moe-w8a8-mtp4-256k-two-host"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			r := newOfficialCatalogRun(t)
			if _, err := imagecatalog.SyncSeed(r.store); err != nil {
				t.Fatal(err)
			}
			if rec := r.do("POST", "/api/v1/inference-templates/import", archive.Bytes()); rec.Code != 200 {
				t.Fatal(rec.Body.String())
			}
			req := oamRankRequest(t, r, tc.model, tc.spec, "user", 2, 4, 8, 1)
			if tc.model == "zai-org/glm-5.3-flash" {
				m, err := r.store.UpsertModel(&store.Model{Source: "local", SourceID: "GLM-5.3-Flash-BF16", Revision: "local", Name: "GLM-5.3-Flash-BF16"})
				if err != nil {
					t.Fatal(err)
				}
				req["model_id"] = m.ID
				// The field BF16 checkpoint occupies about 598.5 GiB per local copy.
				for _, uuid := range []string{"oam-a", "oam-b"} {
					node, err := r.store.NodeByUUID(uuid)
					if err != nil {
						t.Fatal(err)
					}
					ref := store.FileRef{ModelID: m.ID, NodeID: node.ID, StorageID: r.store.DefaultLocalStorageID()}
					if _, err := r.store.RegisterModelFile(ref, "/models/GLM-5.3-Flash-BF16", 1197<<29); err != nil {
						t.Fatal(err)
					}
				}
			}
			body, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			rec := r.do("POST", "/api/v1/evaluate", body)
			var ev dto.EvaluateResponse
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &ev) != nil || !ev.OK || len(ev.RankCommands) != 2 {
				t.Fatalf("preview %d: %.1600s", rec.Code, rec.Body.String())
			}
			for rank, cmd := range ev.RankCommands {
				for flag, want := range map[string]string{"--tensor-parallel-size": "8", "--nnodes": "2", "--node-rank": strconv.Itoa(rank)} {
					if got, _ := deploy.LaunchFlag(cmd.Command, flag); got != want {
						t.Errorf("rank %d %s=%q", rank, flag, got)
					}
				}
				if cmd.Headless != (rank == 1) || cmd.Env["BKCL_RDMA_NICS"] != "rdma"+strconv.Itoa(rank) {
					t.Errorf("rank %d headless=%v rails=%q", rank, cmd.Headless, cmd.Env["BKCL_RDMA_NICS"])
				}
			}
			if rec := r.do("POST", "/api/v1/deployments", body); rec.Code != 201 {
				t.Fatalf("create %d: %.1600s", rec.Code, rec.Body.String())
			}
		})
	}
}
