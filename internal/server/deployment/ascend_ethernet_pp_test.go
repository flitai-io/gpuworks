package deployment

import (
	"fmt"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// TestEvaluateAscendHostEthernetRecommendsIntraNodePP verifies that evaluating
// a 2-node Ascend deployment over Host Ethernet (no accelerator RDMA/HCCS/UB)
// recommends PP=nnodes so inline preflight passes (unblocking UI submit),
// while explicit PP=1 or DP>1 is still rejected with
// COMPUTE_NETWORK_ACCELERATOR_REQUIRED.
func TestEvaluateAscendHostEthernetRecommendsIntraNodePP(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	uuids := []string{"ascend-eth-1", "ascend-eth-2"}
	for idx, uuid := range uuids {
		if _, err := st.RegisterNode(uuid, store.HashToken(uuid), uuid); err != nil {
			t.Fatal(err)
		}
		gpus := make([]proto.GPUInfo, 2)
		for g := range gpus {
			gpus[g] = proto.GPUInfo{
				Index: g, Vendor: "ascend", Name: "Ascend 910B4",
				UUID: fmt.Sprintf("npu-%d-%d", idx, g), MemoryTotalBytes: 64 << 30, Healthy: true,
			}
		}
		status := proto.NodeStatus{
			Sys:  proto.SysInfo{Hostname: uuid, OS: "linux", Arch: "arm64", GPUVendor: "ascend", Framework: "cann", FrameworkVersion: "8.5", RuntimeDriver: "docker"},
			GPUs: gpus,
			Network: &proto.NetInventory{
				Interfaces: []proto.NetInterface{{Name: "eth0", State: "up", Addrs: []string{fmt.Sprintf("10.20.0.%d/24", idx+1)}}},
				Management: &proto.ManagementAddress{Interface: "eth0", IP: fmt.Sprintf("10.20.0.%d", idx+1)},
			},
		}
		if err := st.UpdateNodeStatus(uuid, status); err != nil {
			t.Fatal(err)
		}
	}
	model, err := st.UpsertModel(&store.Model{
		Source: "huggingface", SourceID: "test/ascend-eth-7b", Revision: "main",
		Name: "ascend-eth-7b", WeightBytes: 14 << 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{Store: st})

	baseReq := dto.DeployRequest{
		Name:      "ascend-eth-pp",
		Engine:    "vllm",
		ModelID:   model.ID,
		Image:     "vllm-ascend:test",
		NNodes:    2,
		NodeUUIDs: uuids,
	}

	t.Run("unstated PP recommends PP=2 and passes inline preflight", func(t *testing.T) {
		preview, err := svc.Evaluate(t.Context(), store.DefaultTenantID, dto.EvaluateRequest{DeployRequest: baseReq})
		if err != nil {
			t.Fatalf("evaluate: %v", err)
		}
		if !preview.OK || preview.Preflight == nil || !preview.Preflight.OK {
			t.Fatalf("evaluate failed on Ascend host ethernet with unstated PP: ok=%v preflight=%+v errors=%+v", preview.OK, preview.Preflight, preview.Errors)
		}
		if preview.Parallelism == nil || preview.Parallelism.PP != 2 {
			t.Fatalf("parallelism = %+v, want PP=2", preview.Parallelism)
		}
	})

	t.Run("explicit PP=1 still refused with COMPUTE_NETWORK_ACCELERATOR_REQUIRED", func(t *testing.T) {
		req := baseReq
		req.Placement = &placement.Document{TP: degree(4), PP: degree(1)}
		preview, err := svc.Evaluate(t.Context(), store.DefaultTenantID, dto.EvaluateRequest{DeployRequest: req})
		if err != nil {
			t.Fatalf("evaluate: %v", err)
		}
		if preview.OK || preview.Preflight == nil || preview.Preflight.OK {
			t.Fatalf("explicit PP=1 on Ascend host ethernet should fail: ok=%v preflight=%+v", preview.OK, preview.Preflight)
		}
		var sawCode bool
		for _, fe := range preview.Errors {
			if fe.Code == messages.ErrorComputeNetworkAcceleratorRequired {
				sawCode = true
			}
		}
		if !sawCode {
			t.Fatalf("errors = %+v, want %s", preview.Errors, messages.ErrorComputeNetworkAcceleratorRequired)
		}
	})

	t.Run("DP=2 with PP=2 still refused with COMPUTE_NETWORK_ACCELERATOR_REQUIRED", func(t *testing.T) {
		req := baseReq
		req.Placement = &placement.Document{TP: degree(1), PP: degree(2)}
		req.ExtraArgs = "--data-parallel-size 2"
		preview, err := svc.Evaluate(t.Context(), store.DefaultTenantID, dto.EvaluateRequest{DeployRequest: req})
		if err != nil {
			t.Fatalf("evaluate: %v", err)
		}
		if preview.OK || preview.Preflight == nil || preview.Preflight.OK {
			t.Fatalf("DP=2 on Ascend host ethernet should fail: ok=%v preflight=%+v", preview.OK, preview.Preflight)
		}
		var sawCode bool
		for _, fe := range preview.Errors {
			if fe.Code == messages.ErrorComputeNetworkAcceleratorRequired {
				sawCode = true
			}
		}
		if !sawCode {
			t.Fatalf("errors = %+v, want %s", preview.Errors, messages.ErrorComputeNetworkAcceleratorRequired)
		}
	})
}
