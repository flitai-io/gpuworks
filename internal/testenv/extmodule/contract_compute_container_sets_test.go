//go:build !linux || !dqlite

package extmodule

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/app"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// setsModule makes sets of compute containers.
type setsModule struct {
	host *app.Host
	sets *computecontainer.Sets
}

func (*setsModule) Name() string { return "crew" }

func (*setsModule) UsesAuditStore() {}

func (m *setsModule) Init(_ context.Context, h *app.Host) error {
	m.host, m.sets = h, h.ComputeContainerSets()
	h.MountAPI(m)
	return nil
}

func (m *setsModule) Routes(mt api.Mounter) {
	as := func(action string, do func(r *http.Request, c computecontainer.Caller) (any, error)) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			caller, err := m.host.ComputeContainerCaller(r.Context(), action)
			var answer any
			if err == nil {
				answer, err = do(r, caller)
			}
			if err != nil {
				api.WriteComputeContainerError(w, r, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(answer)
		})
	}
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/crew/machines", Action: "crew.look", Community: true, Scope: api.RouteScopeTenant}, as("crew.look", func(r *http.Request, c computecontainer.Caller) (any, error) {
		return m.sets.Machines(r.Context(), c, dto.ComputeContainerCreateRequest{})
	}))
	mt.Handle(api.RouteSpec{Method: http.MethodGet, Pattern: "/x/crew/sets", Action: "crew.list", Community: true, Scope: api.RouteScopeTenant}, as("crew.list", func(_ *http.Request, c computecontainer.Caller) (any, error) {
		return m.sets.Members(c, "blue")
	}))
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/crew/stop", Action: "crew.stop", Community: true, Scope: api.RouteScopeTenant}, as("crew.stop", func(_ *http.Request, c computecontainer.Caller) (any, error) {
		return map[string]any{}, m.sets.Stop(c, "blue")
	}))
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/crew/borrowed", Action: "crew.borrow", Community: true, Scope: api.RouteScopeTenant}, as("nodes.delete", func(*http.Request, computecontainer.Caller) (any, error) { return map[string]any{}, nil }))
}

// A compiled module has sets of compute containers (Host.ComputeContainerSets,
// ADR 0174): it sees the site's machines and why one can take no member, what it
// does for a caller is audited as its own action and as no other's, its sets are
// not in the server's own list, and the nodes of one learn their addresses for
// each other (Host.NodeGroups).
//
//	go test ./internal/testenv/extmodule -run TestAModuleHasSetsOfComputeContainers -v
func TestAModuleHasSetsOfComputeContainers(t *testing.T) {
	mod := &setsModule{}
	e := testenv.NewOnDiskConfigured(t, func(cfg *app.Config) { cfg.Extensions = app.Extensions{Modules: []app.Module{mod}} })
	st := e.Store()
	var ids []uint
	for i := range 2 {
		n, _, err := st.CreateNodePending(fmt.Sprintf("crew-%d", i))
		if err != nil {
			t.Fatal(err)
		}
		reportCards(t, e, n.UUID, 2)
		address := fmt.Sprintf("10.9.0.%d", i+1)
		inv, _ := json.Marshal(proto.NetInventory{Interfaces: []proto.NetInterface{{Name: "eth0", Addrs: []string{address + "/24"}}}, RDMAPorts: []proto.RDMAPort{},
			Management: &proto.ManagementAddress{Interface: "eth0", IP: address}})
		if err := st.DB().Model(&store.Node{}).Where("id = ?", n.ID).Update("network_inventory", string(inv)).Error; err != nil {
			t.Fatal(err)
		}
		ids = append(ids, n.ID)
	}

	group, err := mod.host.NodeGroups().Of(ids)
	if err != nil || len(group) != 2 {
		t.Fatalf("the group is %+v, %v", group, err)
	}
	for i, n := range group {
		if n.NodeID != ids[i] || n.Address != fmt.Sprintf("10.9.0.%d", i+1) || n.RDMA || n.Env["NCCL_SOCKET_IFNAME"] != "eth0" || n.Env["NCCL_IB_DISABLE"] != "1" {
			t.Errorf("node %d of the group is %+v", i, n)
		}
	}
	if _, err := mod.host.NodeGroups().Of([]uint{ids[0], 999}); err == nil {
		t.Error("a node that does not exist is in a group")
	}
	if parts, err := mod.host.NodeGroups().Among(ids); err != nil || len(parts) != 1 || len(parts[0].Nodes) != 2 {
		t.Errorf("the nodes that reach each other are %+v, %v", parts, err)
	}
	if _, err := mod.host.ComputeContainerCaller(context.Background(), "crew.stop"); err == nil {
		t.Error("a caller without a request")
	}

	c := e.API(t)
	status, body := send(t, c, http.MethodPost, "/api/v1/x/crew/machines", "{}")
	var machines []computecontainer.Machine
	if err := json.Unmarshal(body, &machines); status != http.StatusOK || err != nil || len(machines) != 2 || machines[0].Refused == "" || machines[0].Cards != 2 {
		t.Fatalf("the machines are %d %s", status, body) // no agent is connected
	}
	if status, body := send(t, c, http.MethodPost, "/api/v1/x/crew/borrowed", "{}"); status < 400 {
		t.Errorf("another's action was audited: %d %s", status, body)
	}

	var admin store.User
	if err := st.DB().Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	var members []ccrow.ComputeContainer
	var claim ccrow.SetClaim
	for pos, id := range ids {
		members = append(members, ccrow.ComputeContainer{UserID: admin.ID, Name: fmt.Sprintf("blue-%d", pos), Image: "example.com/base:1", Set: &ccrow.Member{ID: "blue", Module: "crew", Pos: pos}})
		claim.Places = append(claim.Places, ccrow.Place{Pos: pos, Want: ccrow.Want{NodeID: id, Machine: true, Vendor: "nvidia", Count: 2}, Address: group[pos].Address, Env: []ccrow.Env{{Name: "RANK", Value: fmt.Sprint(pos)}},
			Candidate: ccrow.Candidate{NodeID: id, CPUMillis: 1000, MemoryBytes: 1 << 30, ShmBytes: 1 << 29, NodeMemoryBytes: 1 << 30}})
	}
	if err := st.AuditedComputeContainers(store.SystemAudit(store.AuditSourceSeed, "tests.prepare")).InTenant(store.DefaultTenantID).
		CreateComputeContainerSet(members, make([]*ccrow.Volume, 2), 0, claim); err != nil {
		t.Fatal(err)
	}
	var page dto.ComputeContainerPage
	if status, body := send(t, c, http.MethodGet, "/api/v1/compute-containers", ""); status != http.StatusOK || json.Unmarshal(body, &page) != nil || page.Total != 0 {
		t.Errorf("the server's own list is %d %s", status, body)
	}
	var sets map[string][]computecontainer.Member
	if status, body := send(t, c, http.MethodGet, "/api/v1/x/crew/sets", ""); status != http.StatusOK || json.Unmarshal(body, &sets) != nil || len(sets["blue"]) != 2 || sets["blue"][1].Address != "10.9.0.2" {
		t.Fatalf("the module's sets are %d %s", status, body)
	}
	if status, body := send(t, c, http.MethodPost, "/api/v1/x/crew/stop", "{}"); status != http.StatusOK {
		t.Fatalf("stop: %d %s", status, body)
	}
	stopped := 0
	for _, event := range allAuditEvents(t, st) {
		if event.Action == "crew.stop" && event.ObjectKind == "compute_container" && event.ActorName == "admin" {
			stopped++
		}
	}
	if stopped != 2 {
		t.Errorf("%d members were audited as stopped by the module's action, want 2", stopped)
	}
}
