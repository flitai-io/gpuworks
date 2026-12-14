package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestVFPoolChange(t *testing.T) {
	a, st, _, _, caps := cardHealthFixture(t)
	ok := true
	pf := proto.GPUInfo{UUID: "GPU-a", Index: 0, Vendor: accelerator.VendorKunlunxin, Name: "P800 OAM", ArchID: "kl3", MemoryTotalBytes: 96 << 30, PCIeBDF: "0000:3f:00.0", Healthy: true}
	if err := st.UpdateNodeStatus("drain-a", proto.NodeStatus{GPUProbeOK: &ok, GPUs: []proto.GPUInfo{pf}, Sys: proto.SysInfo{RuntimeDriver: "docker"}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	a.d.CallNode = func(_ context.Context, id, method string, params any) (json.RawMessage, error) {
		calls++
		if id != "drain-a" || method != proto.RPCNodeVFPool || *params.(proto.VFPoolChange).To != 4 {
			t.Fatal("unexpected VF change")
		}
		return json.RawMessage(`{"verified":true}`), nil
	}
	post := func(params string, want int) {
		t.Helper()
		code, body := callNode(t, a.changeVFPool, http.MethodPost, "drain-a", "/gpus/vf-pool", `{"uuid":"GPU-a","pcie_bdf":"0000:3f:00.0",`+params+"}")
		if code != want {
			t.Fatalf("got %d %s, want %d", code, body, want)
		}
	}
	post(`"from_count":0,"count":4`, 503)
	*caps = append(*caps, proto.CapVFPool)
	post(`"from_count":4`, 400)
	post(`"from_count":4,"count":2`, 400)
	post(`"from_count":4,"count":0`, 409)
	post(`"from_count":0,"count":4`, 200)
	if calls != 1 {
		t.Fatalf("got %d calls", calls)
	}
}

func TestVFPoolBusySibling(t *testing.T) {
	pf := store.GPU{Vendor: accelerator.VendorKunlunxin, UUID: "pf", Name: "P800 OAM", ArchID: "kl3", PCIeBDF: "0000:03:00.0", MemoryTotal: 96 << 30, Ownership: accelerator.CardHeldElsewhere}
	n := store.Node{State: store.NodeStateOnline, RuntimeDriver: "docker", GPUs: []store.GPU{pf, {Index: 8, PhysicalFunctionBDF: pf.PCIeBDF}, {Index: 13, PhysicalFunctionBDF: pf.PCIeBDF}}}
	pool := vfPool(&n, pf, map[int]planning.GPUAllocation{13: {Instances: []store.Instance{{}}}})
	if pool == nil || pool.Count != 2 || len(pool.Busy) != 1 || pool.Busy[0] != 13 {
		t.Fatalf("busy sibling: %+v", pool)
	}
	if pool = vfPool(&n, pf, nil); pool == nil || len(pool.Busy) != 0 {
		t.Fatalf("idle: %+v", pool)
	}
	n.GPUs = n.GPUs[:1]
	if vfPool(&n, pf, nil) != nil {
		t.Fatal("lost children must not enable splitting")
	}
}
