package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/seed"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestStrataDeepSeekEvaluateAndCreateAdmission(t *testing.T) {
	const modelID = "ista-daslab/deepseek-v4.1-flash-1017-strata"
	catalog, digest, err := seed.CatalogWithDigest()
	if err != nil {
		t.Fatal(err)
	}
	var fixture inferencecatalog.FlatCatalog
	for _, m := range catalog.Models {
		if m.ModelID == modelID {
			fixture.Models = append(fixture.Models, m)
		}
	}
	if len(fixture.Models) != 1 {
		t.Fatal("missing built-in Strata DeepSeek template")
	}

	for _, tc := range []struct {
		name, arch, driver, nodes, reason string
	}{
		{"cross-node", "amd64", "580.65.0", `"nnodes":2,"node_uuids":["strata","worker"]`, "Strata DeepSeek supports one node per instance"},
		{"arm64", "arm64", "580.65.0", `"nnodes":1,"node_uuid":"strata"`, "Strata DeepSeek requires an amd64 node"},
		{"old-driver", "amd64", "550.127.05", `"nnodes":1,"node_uuid":"strata"`, "Strata DeepSeek requires NVIDIA driver 580.65 or newer"},
		{"dual-gpu", "amd64", "580.65.0", `"nnodes":1,"node_uuid":"strata","gpu_indexes":[0,1],"placement":{"tp":2}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newAcquisitionStore(t)
			if err := inferencecatalog.ReconcileUpstreamCatalog(st, fixture, digest); err != nil {
				t.Fatal(err)
			}
			template, err := st.InferenceModelByModelID(modelID)
			if err != nil {
				t.Fatal(err)
			}
			for rank, id := range []string{"strata", "worker"} {
				if _, err := st.RegisterNode(id, store.HashToken("token"), id); err != nil {
					t.Fatal(err)
				}
				card := proto.GPUInfo{Index: 0, Name: "Quadro RTX 8000", Vendor: "nvidia", ArchID: "sm_75",
					ComputeCapability: "7.5", DriverVersion: tc.driver, MemoryTotalBytes: 48 << 30, Healthy: true}
				gpus := []proto.GPUInfo{card}
				if tc.reason == "" {
					card.Index = 1
					card.Name, card.ArchID, card.ComputeCapability = "NVIDIA GeForce RTX 3080", "sm_86", "8.6"
					card.MemoryTotalBytes = 20 << 30
					gpus = append(gpus, card)
				}
				if err := st.UpdateNodeStatus(id, proto.NodeStatus{
					Sys:  proto.SysInfo{Hostname: id, Arch: tc.arch, GPUVendor: "nvidia", Framework: "cuda", FrameworkVersion: "12.4", DiskTotalKB: 1 << 30},
					GPUs: gpus, Network: testManagement(fmt.Sprintf("10.0.0.%d", rank+1)),
				}); err != nil {
					t.Fatal(err)
				}
			}
			h := &apiHandlers{d: Deps{Store: st, Online: func(string) bool { return true }}}
			request := fmt.Sprintf(`{"name":%q,"served_name":%q,"template_id":%d,"template_spec_source":"upstream","template_spec_name":"iq2-xxs-strata-nvidia","engine":"callable","placement_mode":"manual",%s}`,
				tc.name, tc.name, template.ID, tc.nodes)
			eval, status, create := fitParityAnswers(t, h, request)
			if tc.reason == "" {
				if string(eval["ok"]) != "true" || status != http.StatusCreated {
					t.Fatalf("evaluate=%s create=%d %s", eval["errors"], status, create)
				}
				return
			}
			var refusal struct {
				Code string
			}
			if err := json.Unmarshal([]byte(create), &refusal); err != nil {
				t.Fatal(err)
			}
			quotedReason, err := json.Marshal(tc.reason)
			if err != nil {
				t.Fatal(err)
			}
			if string(eval["ok"]) != "false" || status != http.StatusBadRequest || refusal.Code == "" ||
				(!bytes.Contains(eval["errors"], quotedReason) && !bytes.Contains(eval["plan"], quotedReason)) ||
				!bytes.Contains([]byte(create), quotedReason) {
				t.Fatalf("evaluate ok=%s errors=%s plan=%s create=%d %s", eval["ok"], eval["errors"], eval["plan"], status, create)
			}
			rows, err := st.ListDeployments()
			if err != nil || len(rows) != 0 {
				t.Fatalf("refused deployment was persisted: %d rows, %v", len(rows), err)
			}
		})
	}
}
