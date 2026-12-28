package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/partitioncap"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestVFPoolChange(t *testing.T) {
	a, st, _, _, caps := cardHealthFixture(t)
	ok := true
	pf := proto.GPUInfo{UUID: "GPU-a", Index: 0, Vendor: accelerator.VendorKunlunxin, Name: "P800 OAM", ArchID: "kl3", MemoryTotalBytes: 96 << 30, PCIeBDF: "0000:3f:00.0", Healthy: true}
	if err := st.UpdateNodeStatus("drain-a", proto.NodeStatus{GPUProbeOK: &ok, GPUs: []proto.GPUInfo{pf}, Sys: proto.SysInfo{OS: "linux", Arch: "amd64", RuntimeDriver: "docker"}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	var refusal error
	a.d.CallNode = func(_ context.Context, id, method string, params any) (json.RawMessage, error) {
		calls++
		req := params.(proto.VFPoolChange)
		if id != "drain-a" || method != proto.RPCNodeVFPool || req.BDF != "0000:3f:00.0" || *req.To != 4 {
			t.Fatalf("unexpected VF change: %+v", req)
		}
		if refusal != nil {
			return nil, refusal
		}
		return json.RawMessage(`{"verified":true}`), nil
	}
	postBDF := func(bdf, params string, want int) string {
		t.Helper()
		code, body := callNode(t, a.changeVFPool, http.MethodPost, "drain-a", "/gpus/vf-pool", `{"uuid":"GPU-a","pcie_bdf":"`+bdf+`",`+params+"}")
		if code != want {
			t.Fatalf("got %d %s, want %d", code, body, want)
		}
		return body
	}
	post := func(params string, want int) string {
		t.Helper()
		return postBDF("0000:3f:00.0", params, want)
	}
	*caps = append(*caps, proto.CapVFPool)
	post(`"from_count":4`, 400)
	post(`"from_count":4,"count":2`, 400)
	post(`"from_count":0,"count":8`, 400)
	post(`"from_count":0,"count":3`, 400)
	post(`"from_count":4,"count":0`, 409)
	postBDF("00000000:3F:00.0", `"from_count":0,"count":4`, 200)
	if calls != 1 {
		t.Fatalf("got %d calls", calls)
	}
	for _, tc := range []struct {
		code   string
		status int
		want   string
	}{
		{proto.ErrorVFPoolInvalid, http.StatusBadRequest, proto.ErrorVFPoolInvalid},
		{proto.ErrorVFPoolBusy, http.StatusConflict, "VF_POOL_BUSY"},
		{proto.ErrorVFPoolUnsupported, http.StatusConflict, "VF_POOL_CHANGED"},
		{proto.ErrorVFPoolUnverified, http.StatusConflict, "VF_POOL_UNVERIFIED"},
	} {
		refusal = &proto.RPCError{Code: tc.code, Message: "agent refused"}
		if body := post(`"from_count":0,"count":4`, tc.status); !strings.Contains(body, tc.want) {
			t.Fatalf("%s: %s", tc.code, body)
		}
	}
	if calls != 5 {
		t.Fatalf("agent refusal retried, got %d calls", calls)
	}
}

func TestVFPoolBusySibling(t *testing.T) {
	pf := store.GPU{Vendor: accelerator.VendorKunlunxin, UUID: "pf", Name: "P800 OAM", ArchID: "kl3", PCIeBDF: "0000:03:00.0", MemoryTotal: 96 << 30, Ownership: accelerator.CardHeldElsewhere}
	n := store.Node{State: store.NodeStateOnline, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUs: []store.GPU{pf, {Index: 8, UUID: "vf8", Vendor: pf.Vendor, PCIeBDF: "0000:03:01.1", PhysicalFunctionBDF: pf.PCIeBDF}, {Index: 13, UUID: "vf13", Vendor: pf.Vendor, PCIeBDF: "0000:03:01.6", PhysicalFunctionBDF: pf.PCIeBDF}}}
	pool := partitioncap.Decode(planning.PartitionNode(&n)).NativePool(*planning.PartitionGPU(&pf), func(i int) bool { return i == 13 })
	if pool == nil || pool.Count != 2 || len(pool.Busy) != 1 || pool.Busy[0] != 13 {
		t.Fatalf("busy sibling: %+v", pool)
	}
	if pool = partitioncap.Decode(planning.PartitionNode(&n)).NativePool(*planning.PartitionGPU(&pf), func(int) bool { return false }); pool == nil || len(pool.Busy) != 0 {
		t.Fatalf("idle: %+v", pool)
	}
	n.GPUs = n.GPUs[:1]
	if partitioncap.Decode(planning.PartitionNode(&n)).NativePool(*planning.PartitionGPU(&pf), func(int) bool { return false }) != nil {
		t.Fatal("lost children must not enable splitting")
	}
}

// A raw handler has no write ledger, so only the real route can prove a
// before-work refusal. A failure after contacting the agent is ambiguous.
func TestVFPoolUnavailableBeforeWork(t *testing.T) {
	const route = "POST /api/v1/nodes/{uuid}/gpus/vf-pool"
	for _, withRPC := range []bool{false, true} {
		rig := newRefusalRig(t, func(d *Deps) {
			if withRPC {
				d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
					t.Fatal("dispatched maintenance without a capability")
					return nil, nil
				}
			}
		})
		rig.watch.reset()
		method, path, body := refusalProofRequest(route)
		rec := rig.send(method, path, body)
		var answer refusalAnswerBody
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != http.StatusServiceUnavailable ||
			answer.Code != ErrorNodeRPCUnavailable || answer.Retry == nil || *answer.Retry {
			t.Fatalf("RPC configured=%t: %d %s", withRPC, rec.Code, rec.Body)
		}
		if opened, _, _, inside, _ := rig.watch.seen(); opened != 1 || len(inside) != 0 {
			t.Fatalf("ledgers=%d sends=%v", opened, inside)
		}
	}
}

func TestVFPoolNodeReadError(t *testing.T) {
	a, st, _, _, _ := cardHealthFixture(t)
	a.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
		t.Fatal("maintenance cannot run after a failed read")
		return nil, nil
	}
	check := func(id string, want int) {
		t.Helper()
		code, body := callNode(t, a.changeVFPool, http.MethodPost, id, "/gpus/vf-pool", `{"uuid":"pf","pcie_bdf":"0000:03:00.0","from_count":0,"count":4}`)
		if code != want {
			t.Fatalf("got %d %s, want %d", code, body, want)
		}
	}
	check("missing", 404)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	check("drain-a", 500)
}
