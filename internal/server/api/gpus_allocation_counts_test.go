package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/partitioncap"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Replay the issue's 71-card distribution through the real inventory and HTTP
// contract: 41 free, 2 partial, 5 fully allocated, and 23 externally occupied.
func TestGPUAllocationCountsPartitionFleet(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	node, err := rig.st.RegisterNode("allocation-counts", store.HashToken("allocation-counts"), "allocation-counts")
	if err != nil {
		t.Fatal(err)
	}
	cards := make([]proto.GPUInfo, 71)
	for i := range cards {
		cards[i] = proto.GPUInfo{Index: i, UUID: fmt.Sprintf("GPU-count-%d", i), Name: "H100", Vendor: "nvidia", MemoryTotalBytes: 80 << 30, Healthy: true, HealthStatus: "OK"}
		if i >= 7 && i < 30 {
			cards[i].ForeignProcesses = []proto.CardProcess{{PID: 4242, Name: "external", MemoryBytes: 1 << 30}}
		}
	}
	if err := rig.st.UpdateNodeStatus(node.UUID, proto.NodeStatus{GPUs: cards}); err != nil {
		t.Fatal(err)
	}
	dep, err := createDeployment(rig.st, &store.Deployment{Name: "allocation-counts", NodeID: node.ID, State: "active"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		spec := proto.InstanceDesiredState{UUID: fmt.Sprintf("instance-count-%d", i), Engine: "vllm"}
		if i >= 5 {
			spec.VRAMLimitBytes = 16 << 30
		}
		raw, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rig.st.CreateInstance(&store.Instance{UUID: spec.UUID, DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning, GPUIndexes: fmt.Sprintf("[%d]", i), DesiredStateJSON: string(raw)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/api/v1/gpus", "/api/v1/gpus?page=1&page_size=20&allocation_state=partial"} {
		rec := rig.do(rig.session, http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		var response dto.GPUListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Overview struct {
				Allocation json.RawMessage `json:"allocation"`
			} `json:"overview"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil {
			t.Fatal(err)
		}
		want := `{"allocated":5,"allocatable":43,"unusable":23,"unknown":0}`
		if string(wire.Overview.Allocation) != want {
			t.Errorf("%s allocation=%s want %s", path, wire.Overview.Allocation, want)
		}
		counts := response.Overview.Allocation
		if counts.Allocated+counts.Allocatable+counts.Unusable+counts.Unknown != response.Overview.Total {
			t.Errorf("counts %+v do not partition total %d", counts, response.Overview.Total)
		}
		for _, gpu := range response.Items {
			if gpu.AllocationState == "partial" && (gpu.AllocatedBytes <= 0 || gpu.AvailableBytes <= 0) {
				t.Errorf("partial card lost actual capacity: %+v", gpu)
			}
		}
	}
}

func TestGPUAllocationOverviewUsesExclusiveClassification(t *testing.T) {
	for _, tc := range []struct {
		name, nodeState, ownership string
		foreign                    bool
		awake, sleeping            int64
		state                      string
		want                       dto.GPUAllocationOverview
	}{
		{name: "partial dGPU", nodeState: store.NodeStateOnline, awake: 16 << 30, state: "partial", want: dto.GPUAllocationOverview{Allocatable: 1}},
		{name: "full reservation", nodeState: store.NodeStateOnline, awake: 80 << 30, state: "allocated", want: dto.GPUAllocationOverview{Allocated: 1}},
		{name: "sleeping residue with capacity", nodeState: store.NodeStateOnline, sleeping: 1 << 30, state: "partial", want: dto.GPUAllocationOverview{Allocatable: 1}},
		{name: "sleeping residue fills device", nodeState: store.NodeStateOnline, sleeping: 80 << 30, state: "allocated", want: dto.GPUAllocationOverview{Allocated: 1}},
		{name: "offline reserved", nodeState: store.NodeStateOffline, awake: 16 << 30, state: "unknown", want: dto.GPUAllocationOverview{Unknown: 1}},
		{name: "connecting reserved", nodeState: store.NodeStateConnecting, awake: 16 << 30, state: "unknown", want: dto.GPUAllocationOverview{Unknown: 1}},
		{name: "externally occupied with reservation", nodeState: store.NodeStateOnline, foreign: true, awake: 16 << 30, state: "unusable", want: dto.GPUAllocationOverview{Unusable: 1}},
		{name: "passed through with stale reservation", nodeState: store.NodeStateOnline, ownership: accelerator.CardPassedThrough, awake: 16 << 30, state: "unusable", want: dto.GPUAllocationOverview{Unusable: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := store.Node{State: tc.nodeState}
			gpu := store.GPU{MemoryTotal: 80 << 30, HealthStatus: "OK", Ownership: tc.ownership}
			if tc.foreign {
				raw, _ := json.Marshal([]proto.CardProcess{{PID: 4242, Name: "external", MemoryBytes: 1 << 30}})
				gpu.ForeignProcesses = string(raw)
			}
			item := physicalGPU(&node, partitioncap.Reports{}, &gpu, planning.GPUAllocation{AllocatedBytes: tc.awake, SleepingBytes: tc.sleeping}, store.DefaultDeploymentPolicy(), func(uint) *store.Deployment { return nil }, nil)
			if item.AllocationState != tc.state {
				t.Fatalf("state=%s want %s", item.AllocationState, tc.state)
			}
			overview := dto.GPUOverview{}
			accumulateGPUOverview(&overview, &gpu, &item)
			if overview.Allocation != tc.want || overview.Total != 1 {
				t.Fatalf("overview=%+v want counts %+v", overview, tc.want)
			}
		})
	}
}

// A card shared with processes outside the platform (ADR 0068) shows as free
// only what a partition could still be admitted against: the foreign memory
// and the headroom kept beside it are not free.
func TestGPUAvailableBytesLeavesOutForeignMemory(t *testing.T) {
	node := store.Node{State: store.NodeStateOnline, PartitionSafetyProtocol: proto.PartitionSafetyForeignTracked}
	raw, _ := json.Marshal([]proto.CardProcess{{PID: 41235, Name: "python3", MemoryBytes: 62 << 30}})
	gpu := store.GPU{MemoryTotal: 140 << 30, HealthStatus: "OK", ForeignProcesses: string(raw)}
	item := physicalGPU(&node, partitioncap.Reports{}, &gpu, planning.GPUAllocation{AllocatedBytes: 50 << 30}, store.DefaultDeploymentPolicy(), func(uint) *store.Deployment { return nil }, nil)
	if want := int64(140-62-7-50) << 30; item.AvailableBytes != want {
		t.Fatalf("available = %d, want %d (total less foreign, headroom and claims)", item.AvailableBytes, want)
	}
}

// A held card whose foreign memory is not known shows nothing free: what the
// outside processes hold is not zero just because it cannot be read, and no
// partition is admitted onto such a card.
func TestGPUAvailableBytesIsZeroOnAHeldCardWhoseForeignMemoryIsUnknown(t *testing.T) {
	node := store.Node{State: store.NodeStateOnline, PartitionSafetyProtocol: proto.PartitionSafetyForeignTracked}
	for _, holder := range []proto.CardProcess{{Name: "python3", MemoryBytes: 60 << 30}, {PID: 41235, Name: "python3"}} {
		raw, _ := json.Marshal([]proto.CardProcess{holder})
		gpu := store.GPU{MemoryTotal: 140 << 30, HealthStatus: "OK", ForeignProcesses: string(raw)}
		item := physicalGPU(&node, partitioncap.Reports{}, &gpu, planning.GPUAllocation{AllocatedBytes: 16 << 30}, store.DefaultDeploymentPolicy(), func(uint) *store.Deployment { return nil }, nil)
		if item.AvailableBytes != 0 {
			t.Fatalf("holder %+v: available = %d, want 0 on a held card whose foreign memory is unknown", holder, item.AvailableBytes)
		}
	}
}

// What a card does not offer is reported by cause: a sleeper's residue and
// the memory processes outside the platform hold each under its own key, so
// what is left of the total after the allocated, sleeping, foreign and
// available figures is the headroom the deployment policy keeps beside those
// processes. A client can then tell a sleeper from a holder, and a holder's
// reading from memory nobody uses; with no headroom kept, nothing is left.
func TestGPUWithheldMemoryIsReportedByCause(t *testing.T) {
	node := store.Node{State: store.NodeStateOnline, PartitionSafetyProtocol: proto.PartitionSafetyForeignTracked}
	raw, _ := json.Marshal([]proto.CardProcess{{PID: 41235, Name: "python3", MemoryBytes: 62 << 30}})
	shipped := store.DefaultDeploymentPolicy()
	none := shipped
	none.ForeignHeadroomPct, none.ForeignHeadroomMinBytes = 0, 0
	floor := none
	floor.ForeignHeadroomMinBytes = 2 << 30
	for _, tc := range []struct {
		name     string
		foreign  string
		sleeping int64
		policy   store.DeploymentPolicy
		headroom int64
		wire     string
	}{
		{name: "foreign only", foreign: string(raw), policy: shipped, headroom: 7 << 30,
			wire: `"allocated_bytes":53687091200,"sleeping_bytes":0,"foreign_bytes":66571993088,"available_bytes":22548578304,`},
		{name: "sleeper only", sleeping: 3 << 30, policy: shipped,
			wire: `"allocated_bytes":53687091200,"sleeping_bytes":3221225472,"foreign_bytes":0,"available_bytes":93415538688,`},
		{name: "both", foreign: string(raw), sleeping: 3 << 30, policy: shipped, headroom: 7 << 30,
			wire: `"allocated_bytes":53687091200,"sleeping_bytes":3221225472,"foreign_bytes":66571993088,"available_bytes":19327352832,`},
		{name: "foreign, no headroom kept", foreign: string(raw), policy: none,
			wire: `"allocated_bytes":53687091200,"sleeping_bytes":0,"foreign_bytes":66571993088,"available_bytes":30064771072,`},
		{name: "foreign, a floor only", foreign: string(raw), policy: floor, headroom: 2 << 30,
			wire: `"allocated_bytes":53687091200,"sleeping_bytes":0,"foreign_bytes":66571993088,"available_bytes":27917287424,`},
		{name: "no holder, no headroom whatever the policy", policy: floor,
			wire: `"allocated_bytes":53687091200,"sleeping_bytes":0,"foreign_bytes":0,"available_bytes":96636764160,`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gpu := store.GPU{MemoryTotal: 140 << 30, HealthStatus: "OK", ForeignProcesses: tc.foreign}
			item := physicalGPU(&node, partitioncap.Reports{}, &gpu, planning.GPUAllocation{AllocatedBytes: 50 << 30, SleepingBytes: tc.sleeping}, tc.policy, func(uint) *store.Deployment { return nil }, nil)
			if item.SleepingBytes != tc.sleeping {
				t.Fatalf("sleeping = %d, want %d", item.SleepingBytes, tc.sleeping)
			}
			if want := int64(62) << 30; tc.foreign != "" && item.ForeignBytes != want {
				t.Fatalf("foreign = %d, want %d (the holder's reading alone)", item.ForeignBytes, want)
			}
			headroom := item.MemoryTotalBytes - item.AllocatedBytes - item.SleepingBytes - item.ForeignBytes - item.AvailableBytes
			if headroom != tc.headroom {
				t.Fatalf("left unexplained = %d, want the headroom %d", headroom, tc.headroom)
			}
			body, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(body), tc.wire) {
				t.Fatalf("wire JSON lacks %s:\n%s", tc.wire, body)
			}
		})
	}
}

// A held card whose holders' memory is not known counts none of it: the
// card offers nothing, and no figure is invented for the holders.
func TestGPUForeignBytesIsZeroWhenTheHoldersMemoryIsUnknown(t *testing.T) {
	node := store.Node{State: store.NodeStateOnline, PartitionSafetyProtocol: proto.PartitionSafetyForeignTracked}
	raw, _ := json.Marshal([]proto.CardProcess{{PID: 41235, Name: "python3"}})
	gpu := store.GPU{MemoryTotal: 140 << 30, HealthStatus: "OK", ForeignProcesses: string(raw)}
	item := physicalGPU(&node, partitioncap.Reports{}, &gpu, planning.GPUAllocation{}, store.DefaultDeploymentPolicy(), func(uint) *store.Deployment { return nil }, nil)
	if item.ForeignBytes != 0 || item.AvailableBytes != 0 || len(item.ForeignProcesses) != 1 {
		t.Fatalf("foreign %d available %d holders %d, want 0, 0 and the holder listed", item.ForeignBytes, item.AvailableBytes, len(item.ForeignProcesses))
	}
}

// Reproduces the GWKS-1233 8x H20-3e (143771 MiB) ledger inventory: cards that
// an operator enabled scheduling on while processes outside the platform hold
// 107-143 GiB must not read as empty "available" cards (partial while memory
// remains for slices; allocated once foreign memory plus headroom leaves zero
// available bytes). Non-enabled held cards remain unusable.
func TestOperatorEnabledForeignHeldCardsAreNotMarkedAvailable(t *testing.T) {
	const h20Total int64 = 143771 << 20
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	node, err := rig.st.RegisterNode("h20-foreign-ledger", store.HashToken("h20-foreign-ledger"), "172-30-8-111")
	if err != nil {
		t.Fatal(err)
	}
	cards := []proto.GPUInfo{
		{Index: 0, UUID: "GPU-h20-0", PCIeBDF: "0000:10:00.0", Name: "NVIDIA H20-3e", Vendor: "nvidia", MemoryTotalBytes: h20Total, Healthy: true, HealthStatus: "OK",
			ForeignProcesses: []proto.CardProcess{{PID: 1001, Name: "VLLM::EngineCore", MemoryBytes: 131485138944}}},
		{Index: 1, UUID: "GPU-h20-1", PCIeBDF: "0000:20:00.0", Name: "NVIDIA H20-3e", Vendor: "nvidia", MemoryTotalBytes: h20Total, Healthy: true, HealthStatus: "OK"},
		{Index: 2, UUID: "GPU-h20-2", PCIeBDF: "0000:30:00.0", Name: "NVIDIA H20-3e", Vendor: "nvidia", MemoryTotalBytes: h20Total, Healthy: true, HealthStatus: "OK",
			ForeignProcesses: []proto.CardProcess{{PID: 1002, Name: "/usr/bin/python3", MemoryBytes: 107898470400}}},
		{Index: 3, UUID: "GPU-h20-3", PCIeBDF: "0000:35:00.0", Name: "NVIDIA H20-3e", Vendor: "nvidia", MemoryTotalBytes: h20Total, Healthy: true, HealthStatus: "OK",
			ForeignProcesses: []proto.CardProcess{{PID: 1003, Name: "python3", MemoryBytes: 0}}},
		{Index: 4, UUID: "GPU-h20-4", PCIeBDF: "0000:40:00.0", Name: "NVIDIA H20-3e", Vendor: "nvidia", MemoryTotalBytes: h20Total, Healthy: true, HealthStatus: "OK",
			ForeignProcesses: []proto.CardProcess{{PID: 1004, Name: "sglang::scheduler_TP0_EP0", MemoryBytes: 143027863552}}},
		{Index: 5, UUID: "GPU-h20-5", PCIeBDF: "0000:50:00.0", Name: "NVIDIA H20-3e", Vendor: "nvidia", MemoryTotalBytes: h20Total, Healthy: true, HealthStatus: "OK",
			ForeignProcesses: []proto.CardProcess{{PID: 1005, Name: "VLLM::EngineCore", MemoryBytes: 131485138944}}},
		{Index: 6, UUID: "GPU-h20-6", PCIeBDF: "0000:60:00.0", Name: "NVIDIA H20-3e", Vendor: "nvidia", MemoryTotalBytes: h20Total, Healthy: true, HealthStatus: "OK",
			ForeignProcesses: []proto.CardProcess{{PID: 0, Name: "k8s-pod", MemoryBytes: 60 << 30}}},
		{Index: 7, UUID: "GPU-h20-7", PCIeBDF: "0000:70:00.0", Name: "NVIDIA H20-3e", Vendor: "nvidia", MemoryTotalBytes: h20Total, Healthy: true, HealthStatus: "OK",
			ForeignProcesses: []proto.CardProcess{{PID: 1007, Name: "sglang::scheduler_TP0_EP0", MemoryBytes: 144000000000}}},
	}
	if err := rig.st.UpdateNodeStatus(node.UUID, proto.NodeStatus{
		Sys:  proto.SysInfo{OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "nvidia", PartitionSafetyProtocol: proto.PartitionSafetyForeignTracked},
		GPUs: cards,
	}); err != nil {
		t.Fatal(err)
	}
	stored, err := rig.st.NodeWithGPUs(node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	for _, idx := range []int{0, 2, 3, 4, 6, 7} {
		gpu, ok := stored.GPUByIndex(idx)
		if !ok {
			t.Fatalf("missing GPU %d", idx)
		}
		if _, err := rig.st.SetCardScheduling(node.UUID, gpu.Ident, store.CardSchedulingSchedulable); err != nil {
			t.Fatalf("enable GPU %d: %v", idx, err)
		}
	}

	rec := rig.do(rig.session, http.MethodGet, "/api/v1/gpus", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/gpus = %d %s", rec.Code, rec.Body)
	}
	var resp dto.GPUListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	byIndex := map[int]dto.PhysicalGPU{}
	for _, item := range resp.Items {
		byIndex[item.Index] = item
	}
	for _, tc := range []struct {
		index         int
		state         string
		schedulable   bool
		allowed       bool
		foreignBytes  int64
		availBytes    int64
		foreignCount  int
		actionsString string
	}{
		{0, "partial", true, true, 131485138944, 11731940148, 1, "[stopped]"},
		{1, "available", true, false, 0, h20Total, 0, "[stopped]"},
		{2, "partial", true, true, 107898470400, 35318608692, 1, "[stopped]"},
		// Operator-enabled with unknown foreign memory (MemoryBytes == 0 or PID == 0):
		// ForeignHold returns 0, 0, true so available_bytes stays full and state stays available,
		// while foreign_processes still exposes the holder.
		{3, "available", true, true, 0, h20Total, 1, "[stopped]"},
		{4, "partial", true, true, 143027863552, 189215540, 1, "[stopped]"},
		{5, "unusable", false, false, 131485138944, 11731940148, 1, "[stopped schedulable]"},
		{6, "available", true, true, 0, h20Total, 1, "[stopped]"},
		{7, "allocated", true, true, 144000000000, 0, 1, "[stopped]"},
	} {
		got, ok := byIndex[tc.index]
		if !ok {
			t.Fatalf("GPU %d missing from inventory", tc.index)
		}
		if got.AllocationState != tc.state || got.Schedulable != tc.schedulable || got.SchedulingAllowed != tc.allowed ||
			got.ForeignBytes != tc.foreignBytes || got.AvailableBytes != tc.availBytes || len(got.ForeignProcesses) != tc.foreignCount ||
			fmt.Sprint(got.SchedulingActions) != tc.actionsString {
			t.Errorf("GPU %d = state=%q sched=%v allowed=%v foreign=%d avail=%d procs=%d actions=%v, want state=%q sched=%v allowed=%v foreign=%d avail=%d procs=%d actions=%s",
				tc.index, got.AllocationState, got.Schedulable, got.SchedulingAllowed, got.ForeignBytes, got.AvailableBytes, len(got.ForeignProcesses), got.SchedulingActions,
				tc.state, tc.schedulable, tc.allowed, tc.foreignBytes, tc.availBytes, tc.foreignCount, tc.actionsString)
		}
	}
	// 1 clean + 2 unknown-foreign enabled + 3 partial = 6 allocatable; 1 full-foreign = 1 allocated; 1 non-enabled = 1 unusable.
	wantOverview := dto.GPUAllocationOverview{Allocatable: 6, Allocated: 1, Unusable: 1, Unknown: 0}
	if resp.Overview.Allocation != wantOverview {
		t.Fatalf("overview.allocation = %+v, want %+v", resp.Overview.Allocation, wantOverview)
	}
}
