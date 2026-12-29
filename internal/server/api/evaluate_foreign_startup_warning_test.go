package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Reproduces the GWKS-1233 POST /api/v1/evaluate wire contract on an H20-3e
// node where GPU 0 is operator-enabled with 122.5 GiB held outside the
// platform and GPU 5 is held outside without operator enable, for both the
// default tenant and a non-default tenant caller.
func TestEvaluateWarnsOnWholeCardForeignOccupancyAndRefusesUnenabledCard(t *testing.T) {
	const h20Total int64 = 143771 << 20
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	node, err := rig.st.RegisterNode("h20-eval-foreign", store.HashToken("h20-eval-foreign"), "172-30-8-111")
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.st.UpdateNodeStatus(node.UUID, proto.NodeStatus{
		Sys: proto.SysInfo{
			OS: "linux", Arch: "amd64", RuntimeDriver: "docker",
			GPUVendor: "nvidia", Framework: "cuda", FrameworkVersion: "13.0",
			PartitionSafetyProtocol: proto.PartitionSafetyForeignTracked,
		},
		GPUs: []proto.GPUInfo{
			{Index: 0, UUID: "GPU-h20-0", PCIeBDF: "0000:10:00.0", Name: "NVIDIA H20-3e", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0",
				MemoryTotalBytes: h20Total, Healthy: true, HealthStatus: "OK",
				ForeignProcesses: []proto.CardProcess{{PID: 1001, Name: "VLLM::EngineCore", MemoryBytes: 131485138944}}},
			{Index: 5, UUID: "GPU-h20-5", PCIeBDF: "0000:50:00.0", Name: "NVIDIA H20-3e", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0",
				MemoryTotalBytes: h20Total, Healthy: true, HealthStatus: "OK",
				ForeignProcesses: []proto.CardProcess{{PID: 1005, Name: "VLLM::EngineCore", MemoryBytes: 131485138944}}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	stored, err := rig.st.NodeWithGPUs(node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	gpu0, ok := stored.GPUByIndex(0)
	if !ok {
		t.Fatal("missing GPU 0")
	}
	if _, err := rig.st.SetCardScheduling(node.UUID, gpu0.Ident, store.CardSchedulingSchedulable); err != nil {
		t.Fatal(err)
	}
	model, err := rig.st.UpsertModel(&store.Model{
		Source: "huggingface", SourceID: "Qwen/Qwen3-14B", Revision: "main",
		Name: "Qwen/Qwen3-14B", WeightBytes: int64(27.5 * float64(int64(1)<<30)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.UpsertModelFile(&store.ModelFile{
		ModelID: model.ID, StorageID: rig.st.DefaultLocalStorageID(), NodeID: stored.ID,
		State: proto.MFPresent, Path: "/models/qwen3-14b", SizeBytes: model.WeightBytes, Revision: model.Revision,
	}); err != nil {
		t.Fatal(err)
	}

	second, err := rig.st.CreateTenant(context.Background(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), store.NewTenant{
		Slug: "second", Name: "Second",
		Admin: &store.NewTenantAdmin{Username: "tenant-admin", Password: "tenant-password-2026"},
	}, func() *store.TenantLimit { return nil })
	if err != nil {
		t.Fatal(err)
	}
	otherToken, err := managementSessionTestToken(t, rig.st, rig.signer, auth.Claims{
		UserID: second.Admin.ID, Username: second.Admin.Username, Role: second.Admin.Role, TenantID: uint(second.Tenant.ID),
	})
	if err != nil {
		t.Fatal(err)
	}

	evalOn := func(token string, gpuIndex int) struct {
		OK       bool               `json:"ok"`
		Warnings []messages.Warning `json:"warnings"`
		Plan     struct {
			OK      bool `json:"ok"`
			Message struct {
				Code string `json:"code"`
			} `json:"message"`
		} `json:"plan"`
	} {
		t.Helper()
		body := fmt.Sprintf(`{"name":"foreign-14b","served_name":"foreign-14b","model_id":%d,"engine":"vllm","image":"example/vllm:test","quick_params":{"dtype":"bfloat16","max_model_len":1024,"gpu_memory_utilization":0.55},"placement_mode":"manual","node_uuid":%q,"placement":{"gpus":[%d]},"nnodes":1,"replicas":1}`,
			model.ID, node.UUID, gpuIndex)
		rec := rig.do(token, http.MethodPost, "/api/v1/evaluate", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("evaluate GPU %d = %d %s", gpuIndex, rec.Code, rec.Body)
		}
		var out struct {
			OK       bool               `json:"ok"`
			Warnings []messages.Warning `json:"warnings"`
			Plan     struct {
				OK      bool `json:"ok"`
				Message struct {
					Code string `json:"code"`
				} `json:"message"`
			} `json:"plan"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode evaluate GPU %d: %v (%s)", gpuIndex, err, rec.Body)
		}
		return out
	}

	for _, caller := range []struct {
		name  string
		token string
	}{
		{"default tenant", rig.session},
		{"non-default tenant", otherToken},
	} {
		t.Run(caller.name, func(t *testing.T) {
			// GPU 0 (operator-enabled, 122.5 GiB held outside): admitted per ADR 0068,
			// with PLANNING_FOREIGN_OCCUPANCY_STARTUP preserved in warnings.
			on0 := evalOn(caller.token, 0)
			if !on0.OK || !on0.Plan.OK {
				t.Fatalf("GPU 0 evaluate = %+v, want ok=true", on0)
			}
			var found *messages.Warning
			for i := range on0.Warnings {
				if on0.Warnings[i].Code == messages.WarningPlanningForeignOccupancyStartup {
					found = &on0.Warnings[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("GPU 0 evaluate missing %s warning: %+v", messages.WarningPlanningForeignOccupancyStartup, on0.Warnings)
			}
			if found.Params["gpus"] != "0" || found.Params["foreign_gib"] != "122.5" || found.Params["required_gib"] != "77.2" || found.Params["available_gib"] != "17.9" {
				t.Fatalf("GPU 0 warning params = %+v", found.Params)
			}

			// GPU 5 (not operator-enabled, 122.5 GiB held outside): refused outright.
			on5 := evalOn(caller.token, 5)
			if on5.OK || on5.Plan.OK || on5.Plan.Message.Code != scheduler.ReasonGPUsHeldOutsidePlatform {
				t.Fatalf("GPU 5 evaluate = %+v, want refused with %s", on5, scheduler.ReasonGPUsHeldOutsidePlatform)
			}
		})
	}
}

// Verifies that multi-node distributed and PD (single-unit and multi-unit on
// the same node) evaluations attribute PLANNING_FOREIGN_OCCUPANCY_STARTUP to
// the exact node, rank, PD role, and unit index.
func TestEvaluateForeignOccupancyStartupWarningCarriesRankAndPDUnit(t *testing.T) {
	const pdDecode = `{"mode":"vllm-nixl","roles":{"prefill":{"tp":1,"units":[{"node_uuid":"pd-a","gpus":[0]}]},"decode":{"tp":1,"units":[{"node_uuid":"pd-b","gpus":[1]}]}}}`
	const pdTwoDecodeUnits = `{"mode":"vllm-nixl","roles":{"prefill":{"tp":1,"units":[{"node_uuid":"pd-a","gpus":[0]}]},"decode":{"tp":1,"units":[{"node_uuid":"pd-b","gpus":[0]},{"node_uuid":"pd-b","gpus":[1]}]}}}`
	for _, tc := range []struct {
		name      string
		placement string
		want      []map[string]any
	}{
		{
			name:      "pd decode on foreign-held card",
			placement: pdDecode,
			want: []map[string]any{
				{"gpus": "1", "node": "pd-b", "rank": float64(0), "role": "decode"},
			},
		},
		{
			name:      "pd multiple decode units on same node",
			placement: pdTwoDecodeUnits,
			want: []map[string]any{
				{"gpus": "0", "node": "pd-b", "rank": float64(0), "role": "decode", "unit": float64(0)},
				{"gpus": "1", "node": "pd-b", "rank": float64(0), "role": "decode", "unit": float64(1)},
			},
		},
		{
			name: "distributed multi-node",
			want: []map[string]any{
				{"gpus": "1", "node": "pd-b", "rank": float64(1)},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, st := pdAPIFixture(t)
			nodeB, err := st.NodeWithGPUs("pd-b")
			if err != nil {
				t.Fatal(err)
			}
			// Report 70 GiB external processes on both 80 GiB cards of pd-b and enable scheduling.
			var gpus []proto.GPUInfo
			for _, g := range nodeB.GPUs {
				gpus = append(gpus, proto.GPUInfo{
					Index: g.Index, UUID: g.UUID, PCIeBDF: g.PCIeBDF, Name: g.Name, Vendor: g.Vendor,
					ArchID: g.ArchID, ComputeCapability: g.ComputeCapability, MemoryTotalBytes: g.MemoryTotal,
					Healthy: true, HealthStatus: "OK",
					ForeignProcesses: []proto.CardProcess{{PID: 2000 + g.Index, Name: "VLLM::EngineCore", MemoryBytes: 70 << 30}},
				})
			}
			if err := st.UpdateNodeStatus(nodeB.UUID, proto.NodeStatus{
				Sys: proto.SysInfo{
					OS: nodeB.OS, Arch: nodeB.Arch, RuntimeDriver: nodeB.RuntimeDriver,
					GPUVendor: nodeB.GPUVendor, Framework: nodeB.Framework, FrameworkVersion: nodeB.FrameworkVersion,
					PartitionSafetyProtocol: proto.PartitionSafetyForeignTracked,
				},
				GPUs: gpus,
			}); err != nil {
				t.Fatal(err)
			}
			nodeB, err = st.NodeWithGPUs("pd-b")
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range nodeB.GPUs {
				if _, err := st.SetCardScheduling(nodeB.UUID, g.Ident, store.CardSchedulingSchedulable); err != nil {
					t.Fatalf("enable pd-b GPU %d: %v", g.Index, err)
				}
			}
			model, err := st.UpsertModel(&store.Model{
				Source: "huggingface", SourceID: "Qwen/Qwen3-14B", Revision: "main",
				Name: "Qwen/Qwen3-14B", WeightBytes: 28 << 30,
			})
			if err != nil {
				t.Fatal(err)
			}
			body := pdBody(model.ID, tc.placement, `,"placement_mode":"manual"`)
			if tc.placement == "" {
				body = fmt.Sprintf(`{"name":"multi","model_id":%d,"engine":"vllm","image":"vllm/vllm-openai:v0.25.1","nnodes":2,"node_uuids":["pd-a","pd-b"],"placement_mode":"manual","quick_params":{"gpu_memory_utilization":0.55,"max_model_len":4096},"placement":{"tp":2,"gpus":[1]}}`, model.ID)
			}
			preview := httptest.NewRecorder()
			h.evaluate(preview, httptest.NewRequest(http.MethodPost, "/api/v1/evaluate", strings.NewReader(body)))
			var resp dto.EvaluateResponse
			if err := json.Unmarshal(preview.Body.Bytes(), &resp); err != nil || preview.Code != http.StatusOK || !resp.OK {
				t.Fatalf("evaluate = %d ok=%v errors=%+v plan=%+v err=%v", preview.Code, resp.OK, resp.Errors, resp.Plan, err)
			}
			var got []messages.Warning
			for _, w := range resp.Warnings {
				if w.Code == messages.WarningPlanningForeignOccupancyStartup {
					got = append(got, w)
				}
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %d %s warnings (%+v), want %d", len(got), messages.WarningPlanningForeignOccupancyStartup, got, len(tc.want))
			}
			for i, want := range tc.want {
				for key, wantVal := range want {
					if got[i].Params[key] != wantVal {
						t.Errorf("warning[%d].Params[%q] = %#v, want %#v (all=%+v)", i, key, got[i].Params[key], wantVal, got[i].Params)
					}
				}
				if _, hasUnit := want["unit"]; !hasUnit {
					if _, present := got[i].Params["unit"]; present {
						t.Errorf("warning[%d] unexpectedly carries unit: %+v", i, got[i].Params)
					}
				}
			}
		})
	}
}
